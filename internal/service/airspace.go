package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// MaxAirspaceSizeBytes caps one stored airspace file. Airspace datasets
// (OpenAir, CUP, and similar text formats) are small; the limit only exists to
// protect memory and disk on the server.
const MaxAirspaceSizeBytes int64 = 16 << 20

// MaxAirspaceFilenameRunes caps the stored name of an airspace file.
const MaxAirspaceFilenameRunes = 120

const (
	airspaceSelectionFilename = "current.json"
	legacyAirspaceDataName    = "airspace.dat"
	legacyAirspaceMetaName    = "airspace.json"
	legacyDefaultAirspaceName = "airspace.txt"
)

var (
	ErrAirspaceNotFound = errors.New("airspace file not found")
	ErrAirspaceExists   = errors.New("airspace file already exists")
	ErrInvalidAirspace  = errors.New("invalid airspace file")
	ErrAirspaceTooLarge = errors.New("airspace file exceeds the maximum upload size")
)

// AirspaceFile describes one airspace file stored on the server.
type AirspaceFile struct {
	Filename    string    `json:"filename"`
	SizeBytes   int64     `json:"size_bytes"`
	SHA256      string    `json:"sha256,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
	Current     bool      `json:"current"`
	DownloadURL string    `json:"download_url"`
}

// AirspaceListing reports every stored airspace file plus the current one.
type AirspaceListing struct {
	Current *AirspaceFile  `json:"current"`
	Files   []AirspaceFile `json:"files"`
}

// AirspaceSnapshot is an immutable view of one airspace file. Content is shared
// between callers and must never be modified.
type AirspaceSnapshot struct {
	AirspaceFile
	Content []byte `json:"-"`
}

type airspaceSelection struct {
	Filename string `json:"filename"`
}

type legacyAirspaceMetadata struct {
	Filename  string    `json:"filename"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AirspaceService stores any number of airspace files in one directory and
// publishes exactly one of them as the current file for every client. File
// names are the only title clients see, so no separate display name is stored.
type AirspaceService struct {
	root    string
	mu      sync.RWMutex
	current *AirspaceSnapshot
}

func NewAirspaceService(storageRoot string) (*AirspaceService, error) {
	storageRoot = strings.TrimSpace(storageRoot)
	if storageRoot == "" {
		return nil, ErrInvalidAirspace
	}
	root, err := filepath.Abs(storageRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve airspace storage directory: %w", err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, fmt.Errorf("create airspace storage directory: %w", err)
	}
	service := &AirspaceService{root: root}
	if err := service.migrateLegacy(); err != nil {
		return nil, err
	}
	if err := service.loadCurrent(); err != nil {
		return nil, err
	}
	return service, nil
}

// migrateLegacy adopts the pre-multi-file layout (airspace.dat plus
// airspace.json) by renaming the stored file to its recorded name and marking
// it current.
func (s *AirspaceService) migrateLegacy() error {
	legacyData := filepath.Join(s.root, legacyAirspaceDataName)
	info, err := os.Lstat(legacyData)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect legacy airspace file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("legacy airspace file is not a regular file")
	}
	name := legacyDefaultAirspaceName
	if raw, readErr := os.ReadFile(filepath.Join(s.root, legacyAirspaceMetaName)); readErr == nil {
		var metadata legacyAirspaceMetadata
		if jsonErr := json.Unmarshal(raw, &metadata); jsonErr == nil {
			if sanitized, ok := sanitizeAirspaceFilename(metadata.Filename); ok {
				name = sanitized
			}
		}
	}
	target := filepath.Join(s.root, name)
	if _, err := os.Lstat(target); errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(legacyData, target); err != nil {
			return fmt.Errorf("migrate legacy airspace file: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("inspect migrated airspace file: %w", err)
	} else if err := os.Remove(legacyData); err != nil {
		return fmt.Errorf("remove legacy airspace file: %w", err)
	}
	if err := os.Remove(filepath.Join(s.root, legacyAirspaceMetaName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove legacy airspace metadata: %w", err)
	}
	if _, err := os.Lstat(filepath.Join(s.root, airspaceSelectionFilename)); errors.Is(err, os.ErrNotExist) {
		if err := s.writeSelection(name); err != nil {
			return err
		}
	}
	return nil
}

func (s *AirspaceService) loadCurrent() error {
	raw, err := os.ReadFile(filepath.Join(s.root, airspaceSelectionFilename))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read airspace selection: %w", err)
	}
	var selection airspaceSelection
	if err := json.Unmarshal(raw, &selection); err != nil {
		return fmt.Errorf("decode airspace selection: %w", err)
	}
	name, ok := sanitizeAirspaceFilename(selection.Filename)
	if !ok {
		return nil
	}
	snapshot, err := s.readSnapshot(name)
	if errors.Is(err, ErrAirspaceNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	s.current = snapshot
	return nil
}

// Current returns the published airspace file, or ErrAirspaceNotFound when no
// file has been selected yet.
func (s *AirspaceService) Current(ctx context.Context) (*AirspaceSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.current == nil {
		return nil, ErrAirspaceNotFound
	}
	snapshot := *s.current
	return &snapshot, nil
}

// List reports every stored airspace file together with the current selection.
func (s *AirspaceService) List(ctx context.Context) (AirspaceListing, error) {
	if err := ctx.Err(); err != nil {
		return AirspaceListing{}, err
	}
	items, err := os.ReadDir(s.root)
	if err != nil {
		return AirspaceListing{}, fmt.Errorf("read airspace storage directory: %w", err)
	}
	s.mu.RLock()
	current := s.current
	s.mu.RUnlock()

	listing := AirspaceListing{Files: make([]AirspaceFile, 0, len(items))}
	for _, item := range items {
		name := item.Name()
		if item.IsDir() || name == airspaceSelectionFilename || strings.HasPrefix(name, ".") {
			continue
		}
		info, err := item.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > MaxAirspaceSizeBytes {
			continue
		}
		file := AirspaceFile{
			Filename:    name,
			SizeBytes:   info.Size(),
			UpdatedAt:   info.ModTime().UTC(),
			DownloadURL: "/api/v1/airspace/files/" + name,
		}
		if current != nil && current.Filename == name {
			file.Current = true
			file.SHA256 = current.SHA256
			listing.Current = &file
		}
		listing.Files = append(listing.Files, file)
	}
	sort.Slice(listing.Files, func(i, j int) bool {
		if listing.Files[i].Current != listing.Files[j].Current {
			return listing.Files[i].Current
		}
		return strings.ToLower(listing.Files[i].Filename) < strings.ToLower(listing.Files[j].Filename)
	})
	return listing, nil
}

// Add stores a new airspace file. Existing files are never overwritten; delete
// the old file first. When nothing is selected yet the new file is published
// immediately so clients always have something to download.
func (s *AirspaceService) Add(ctx context.Context, filename string, source io.Reader) (*AirspaceFile, error) {
	if source == nil {
		return nil, ErrInvalidAirspace
	}
	name, ok := sanitizeAirspaceFilename(filename)
	if !ok {
		return nil, ErrInvalidAirspace
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	content, err := io.ReadAll(io.LimitReader(source, MaxAirspaceSizeBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read airspace upload: %w", err)
	}
	if int64(len(content)) > MaxAirspaceSizeBytes {
		return nil, ErrAirspaceTooLarge
	}
	if err := validateAirspaceContent(content); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	target := filepath.Join(s.root, name)
	if _, err := os.Lstat(target); err == nil {
		return nil, ErrAirspaceExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect airspace file: %w", err)
	}
	if err := s.writeAtomically(name, content); err != nil {
		return nil, err
	}
	snapshot := newAirspaceSnapshot(name, content, time.Now().UTC())
	selectNew := s.current == nil
	if selectNew {
		if err := s.writeSelection(name); err != nil {
			return nil, err
		}
		s.current = snapshot
	}
	file := snapshot.AirspaceFile
	file.Current = selectNew
	file.DownloadURL = "/api/v1/airspace/files/" + name
	return &file, nil
}

// Select publishes an already stored airspace file as the current file.
func (s *AirspaceService) Select(ctx context.Context, filename string) (*AirspaceFile, error) {
	name, ok := sanitizeAirspaceFilename(filename)
	if !ok || name != strings.TrimSpace(filename) {
		return nil, ErrInvalidAirspace
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := s.readSnapshot(name)
	if err != nil {
		return nil, err
	}
	if err := s.writeSelection(name); err != nil {
		return nil, err
	}
	s.current = snapshot
	file := snapshot.AirspaceFile
	file.Current = true
	file.DownloadURL = "/api/v1/airspace/files/" + name
	return &file, nil
}

// Delete removes a stored airspace file. Deleting the current file clears the
// selection so clients stop downloading it.
func (s *AirspaceService) Delete(ctx context.Context, filename string) error {
	name, ok := sanitizeAirspaceFilename(filename)
	if !ok || name != strings.TrimSpace(filename) {
		return ErrInvalidAirspace
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	target := filepath.Join(s.root, name)
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrAirspaceNotFound
		}
		return fmt.Errorf("inspect airspace file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return ErrInvalidAirspace
	}
	if err := os.Remove(target); err != nil {
		return fmt.Errorf("delete airspace file: %w", err)
	}
	if s.current != nil && s.current.Filename == name {
		s.current = nil
		if err := os.Remove(filepath.Join(s.root, airspaceSelectionFilename)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("clear airspace selection: %w", err)
		}
	}
	return nil
}

// Open returns a snapshot of one stored airspace file.
func (s *AirspaceService) Open(ctx context.Context, filename string) (*AirspaceSnapshot, error) {
	name, ok := sanitizeAirspaceFilename(filename)
	if !ok || name != strings.TrimSpace(filename) {
		return nil, ErrInvalidAirspace
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.readSnapshot(name)
}

func (s *AirspaceService) readSnapshot(name string) (*AirspaceSnapshot, error) {
	target := filepath.Join(s.root, name)
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrAirspaceNotFound
		}
		return nil, fmt.Errorf("inspect airspace file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, ErrInvalidAirspace
	}
	if info.Size() > MaxAirspaceSizeBytes {
		return nil, ErrAirspaceTooLarge
	}
	content, err := os.ReadFile(target)
	if err != nil {
		return nil, fmt.Errorf("read airspace file: %w", err)
	}
	return newAirspaceSnapshot(name, content, info.ModTime().UTC()), nil
}

func (s *AirspaceService) writeSelection(name string) error {
	payload, err := json.Marshal(airspaceSelection{Filename: name})
	if err != nil {
		return fmt.Errorf("encode airspace selection: %w", err)
	}
	return s.writeAtomically(airspaceSelectionFilename, payload)
}

func (s *AirspaceService) writeAtomically(name string, content []byte) error {
	temporary, err := os.CreateTemp(s.root, "."+name+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary airspace file: %w", err)
	}
	temporaryPath := temporary.Name()
	removeTemporary := func() { _ = os.Remove(temporaryPath) }
	if err := temporary.Chmod(0600); err != nil {
		temporary.Close()
		removeTemporary()
		return fmt.Errorf("secure temporary airspace file: %w", err)
	}
	if _, err := temporary.Write(content); err != nil {
		temporary.Close()
		removeTemporary()
		return fmt.Errorf("write airspace file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		removeTemporary()
		return fmt.Errorf("flush airspace file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		removeTemporary()
		return fmt.Errorf("close airspace file: %w", err)
	}
	if err := os.Rename(temporaryPath, filepath.Join(s.root, name)); err != nil {
		removeTemporary()
		return fmt.Errorf("store airspace file: %w", err)
	}
	return nil
}

func newAirspaceSnapshot(name string, content []byte, updatedAt time.Time) *AirspaceSnapshot {
	sum := sha256.Sum256(content)
	return &AirspaceSnapshot{
		AirspaceFile: AirspaceFile{
			Filename:  name,
			SizeBytes: int64(len(content)),
			SHA256:    hex.EncodeToString(sum[:]),
			UpdatedAt: updatedAt,
		},
		Content: content,
	}
}

func sanitizeAirspaceFilename(raw string) (string, bool) {
	name := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	name = strings.TrimSpace(path.Base(name))
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return "", false
	}
	if name == airspaceSelectionFilename {
		return "", false
	}
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxAirspaceFilenameRunes {
		return "", false
	}
	for _, character := range name {
		if character < 0x20 || character == 0x7f {
			return "", false
		}
	}
	return name, true
}

func validateAirspaceContent(content []byte) error {
	if len(content) == 0 || !utf8.Valid(content) {
		return ErrInvalidAirspace
	}
	trimmed := content
	if len(trimmed) > 3 && trimmed[0] == 0xef && trimmed[1] == 0xbb && trimmed[2] == 0xbf {
		trimmed = trimmed[3:]
	}
	if len(strings.TrimSpace(string(trimmed))) == 0 {
		return ErrInvalidAirspace
	}
	for _, b := range content {
		if b == 0 {
			return ErrInvalidAirspace
		}
	}
	return nil
}
