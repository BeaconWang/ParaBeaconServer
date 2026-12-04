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
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// MaxAirspaceSizeBytes caps the airspace file an administrator may publish.
// Airspace datasets (OpenAir, CUP, and similar text formats) are small; the
// limit only exists to protect memory and disk on the server.
const MaxAirspaceSizeBytes int64 = 16 << 20

// MaxAirspaceFilenameRunes caps the stored display name of the airspace file.
const MaxAirspaceFilenameRunes = 120

const (
	airspaceDataFilename     = "airspace.dat"
	airspaceMetadataFilename = "airspace.json"
	defaultAirspaceFilename  = "airspace.txt"
)

var (
	ErrAirspaceNotFound = errors.New("airspace file not found")
	ErrInvalidAirspace  = errors.New("invalid airspace file")
	ErrAirspaceTooLarge = errors.New("airspace file exceeds the maximum upload size")
)

// AirspaceFile describes the currently published airspace file.
type AirspaceFile struct {
	Filename  string    `json:"filename"`
	SizeBytes int64     `json:"size_bytes"`
	SHA256    string    `json:"sha256"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AirspaceSnapshot is an immutable view of the current airspace file. Content
// is shared between callers and must never be modified.
type AirspaceSnapshot struct {
	AirspaceFile
	Content []byte `json:"-"`
}

type airspaceMetadata struct {
	Filename  string    `json:"filename"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AirspaceService keeps exactly one current airspace file. The file is stored
// on disk for restarts and cached in memory so downloads never race with a
// replacement (which matters on Windows, where renaming an open file fails).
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
	if err := service.load(); err != nil {
		return nil, err
	}
	return service, nil
}

func (s *AirspaceService) load() error {
	dataPath := filepath.Join(s.root, airspaceDataFilename)
	info, err := os.Lstat(dataPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect stored airspace file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("stored airspace file is not a regular file")
	}
	content, err := os.ReadFile(dataPath)
	if err != nil {
		return fmt.Errorf("read stored airspace file: %w", err)
	}
	if int64(len(content)) > MaxAirspaceSizeBytes {
		return fmt.Errorf("stored airspace file exceeds the maximum size")
	}

	filename, updatedAt := defaultAirspaceFilename, info.ModTime().UTC()
	rawMetadata, readErr := os.ReadFile(filepath.Join(s.root, airspaceMetadataFilename))
	switch {
	case readErr == nil:
		var metadata airspaceMetadata
		if jsonErr := json.Unmarshal(rawMetadata, &metadata); jsonErr == nil {
			if name, ok := sanitizeAirspaceFilename(metadata.Filename); ok {
				filename = name
			}
			if !metadata.UpdatedAt.IsZero() {
				updatedAt = metadata.UpdatedAt.UTC()
			}
		}
	case !errors.Is(readErr, os.ErrNotExist):
		return fmt.Errorf("read airspace metadata: %w", readErr)
	}

	sum := sha256.Sum256(content)
	s.current = &AirspaceSnapshot{
		AirspaceFile: AirspaceFile{
			Filename:  filename,
			SizeBytes: int64(len(content)),
			SHA256:    hex.EncodeToString(sum[:]),
			UpdatedAt: updatedAt,
		},
		Content: content,
	}
	return nil
}

// Current returns the published airspace file, or ErrAirspaceNotFound when no
// file has been published yet.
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

// Replace atomically publishes content as the new current airspace file. The
// previous file is discarded; only one airspace file is ever served.
func (s *AirspaceService) Replace(ctx context.Context, filename string, source io.Reader) (*AirspaceSnapshot, error) {
	if source == nil {
		return nil, ErrInvalidAirspace
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, ok := sanitizeAirspaceFilename(filename)
	if !ok {
		name = defaultAirspaceFilename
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

	updatedAt := time.Now().UTC()
	sum := sha256.Sum256(content)
	snapshot := &AirspaceSnapshot{
		AirspaceFile: AirspaceFile{
			Filename:  name,
			SizeBytes: int64(len(content)),
			SHA256:    hex.EncodeToString(sum[:]),
			UpdatedAt: updatedAt,
		},
		Content: content,
	}
	metadata, err := json.Marshal(airspaceMetadata{Filename: name, UpdatedAt: updatedAt})
	if err != nil {
		return nil, fmt.Errorf("encode airspace metadata: %w", err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// Metadata is cosmetic (the filename shown to administrators); the data file
	// is authoritative, so it is replaced last and only then made visible.
	if err := s.writeAtomically(airspaceMetadataFilename, metadata); err != nil {
		return nil, err
	}
	if err := s.writeAtomically(airspaceDataFilename, content); err != nil {
		return nil, err
	}
	s.current = snapshot
	return snapshot, nil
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
		return fmt.Errorf("replace airspace file: %w", err)
	}
	return nil
}

func sanitizeAirspaceFilename(raw string) (string, bool) {
	name := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	name = strings.TrimSpace(path.Base(name))
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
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
