package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	MaxFileManagerNameLength  = 120
	MaxFileManagerDepth       = 12
	MaxFileManagerUploadBytes = 100 << 20

	fileManagerTempDirName    = ".uploads"
	fileManagerDirPermission  = 0o750
	fileManagerFilePermission = 0o640
)

var (
	ErrFileManagerInvalidPath = errors.New("invalid file manager path")
	ErrFileManagerNotFound    = errors.New("file manager entry not found")
	ErrFileManagerConflict    = errors.New("file manager entry already exists")
	ErrFileManagerTooLarge    = errors.New("file manager upload is too large")
)

type FileManagerEntry struct {
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	Kind       string    `json:"kind"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modified_at"`
}

type FileManagerListing struct {
	Path    string             `json:"path"`
	Entries []FileManagerEntry `json:"entries"`
}

// FileManager exposes one shared directory tree for browsing, uploading and
// deleting files. Every path is resolved inside root, symbolic links are
// rejected, and names starting with a dot are reserved for internal use.
type FileManager struct {
	root string
	temp string
}

func NewFileManager(root string) (*FileManager, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, errors.New("file manager storage directory is required")
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve file manager storage directory: %w", err)
	}
	if err := os.MkdirAll(absolute, fileManagerDirPermission); err != nil {
		return nil, fmt.Errorf("create file manager storage directory: %w", err)
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, ErrFileManagerInvalidPath
	}
	temp := filepath.Join(absolute, fileManagerTempDirName)
	if err := os.MkdirAll(temp, 0o700); err != nil {
		return nil, fmt.Errorf("create file manager staging directory: %w", err)
	}
	return &FileManager{root: absolute, temp: temp}, nil
}

func (m *FileManager) List(ctx context.Context, dir string) (FileManagerListing, error) {
	cleaned, err := m.resolveDirectory(dir)
	if err != nil {
		return FileManagerListing{}, err
	}
	if err := ctx.Err(); err != nil {
		return FileManagerListing{}, err
	}
	directory := filepath.Join(m.root, filepath.FromSlash(cleaned))
	items, err := os.ReadDir(directory)
	if err != nil {
		return FileManagerListing{}, translateFileManagerError(err)
	}
	entries := make([]FileManagerEntry, 0, len(items))
	for _, item := range items {
		if item.Name() == fileManagerTempDirName || strings.HasPrefix(item.Name(), ".") {
			continue
		}
		info, err := item.Info()
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		kind := "file"
		size := info.Size()
		if info.IsDir() {
			kind = "directory"
			size = 0
		} else if !info.Mode().IsRegular() {
			continue
		}
		entries = append(entries, FileManagerEntry{
			Name:       item.Name(),
			Path:       fileManagerPublicPath(joinFileManagerPath(cleaned, item.Name())),
			Kind:       kind,
			Size:       size,
			ModifiedAt: info.ModTime().UTC(),
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Kind != entries[j].Kind {
			return entries[i].Kind == "directory"
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return FileManagerListing{Path: fileManagerPublicPath(cleaned), Entries: entries}, nil
}

func (m *FileManager) CreateDirectory(ctx context.Context, path string) (FileManagerEntry, error) {
	cleaned, err := cleanFileManagerPath(path)
	if err != nil || cleaned == "" {
		return FileManagerEntry{}, ErrFileManagerInvalidPath
	}
	if err := ctx.Err(); err != nil {
		return FileManagerEntry{}, err
	}
	target := filepath.Join(m.root, filepath.FromSlash(cleaned))
	if _, err := os.Lstat(target); err == nil {
		return FileManagerEntry{}, ErrFileManagerConflict
	} else if !errors.Is(err, os.ErrNotExist) {
		return FileManagerEntry{}, translateFileManagerError(err)
	}
	if _, err := m.ensureExistingAncestors(cleaned); err != nil {
		return FileManagerEntry{}, err
	}
	if err := os.MkdirAll(target, fileManagerDirPermission); err != nil {
		return FileManagerEntry{}, translateFileManagerError(err)
	}
	info, err := os.Lstat(target)
	if err != nil {
		return FileManagerEntry{}, translateFileManagerError(err)
	}
	return FileManagerEntry{
		Name:       filepath.Base(target),
		Path:       fileManagerPublicPath(cleaned),
		Kind:       "directory",
		ModifiedAt: info.ModTime().UTC(),
	}, nil
}

func (m *FileManager) Upload(ctx context.Context, dir, name string, source io.Reader) (FileManagerEntry, error) {
	if source == nil {
		return FileManagerEntry{}, ErrFileManagerInvalidPath
	}
	if err := validateFileManagerName(name); err != nil {
		return FileManagerEntry{}, err
	}
	cleaned, err := m.resolveDirectory(dir)
	if err != nil {
		return FileManagerEntry{}, err
	}
	if err := ctx.Err(); err != nil {
		return FileManagerEntry{}, err
	}
	target := filepath.Join(m.root, filepath.FromSlash(cleaned), name)
	if existing, err := os.Lstat(target); err == nil {
		if existing.IsDir() || existing.Mode()&os.ModeSymlink != 0 {
			return FileManagerEntry{}, ErrFileManagerConflict
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return FileManagerEntry{}, translateFileManagerError(err)
	}

	staged, err := os.CreateTemp(m.temp, "upload-*")
	if err != nil {
		return FileManagerEntry{}, fmt.Errorf("stage file manager upload: %w", err)
	}
	stagedPath := staged.Name()
	defer func() {
		_ = staged.Close()
		_ = os.Remove(stagedPath)
	}()

	written, err := io.Copy(staged, io.LimitReader(source, MaxFileManagerUploadBytes+1))
	if err != nil {
		return FileManagerEntry{}, fmt.Errorf("write file manager upload: %w", err)
	}
	if written > MaxFileManagerUploadBytes {
		return FileManagerEntry{}, ErrFileManagerTooLarge
	}
	if err := staged.Sync(); err != nil {
		return FileManagerEntry{}, fmt.Errorf("flush file manager upload: %w", err)
	}
	if err := staged.Close(); err != nil {
		return FileManagerEntry{}, fmt.Errorf("close file manager upload: %w", err)
	}
	if err := os.Chmod(stagedPath, fileManagerFilePermission); err != nil {
		return FileManagerEntry{}, fmt.Errorf("secure file manager upload: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return FileManagerEntry{}, err
	}
	if err := os.Rename(stagedPath, target); err != nil {
		return FileManagerEntry{}, translateFileManagerError(err)
	}
	info, err := os.Lstat(target)
	if err != nil {
		return FileManagerEntry{}, translateFileManagerError(err)
	}
	return FileManagerEntry{
		Name:       name,
		Path:       fileManagerPublicPath(joinFileManagerPath(cleaned, name)),
		Kind:       "file",
		Size:       info.Size(),
		ModifiedAt: info.ModTime().UTC(),
	}, nil
}

func (m *FileManager) Open(ctx context.Context, path string) (*os.File, os.FileInfo, error) {
	cleaned, err := cleanFileManagerPath(path)
	if err != nil || cleaned == "" {
		return nil, nil, ErrFileManagerInvalidPath
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	resolved, err := guardFileManagerTraversal(m.root, fileManagerPublicPath(cleaned))
	if err != nil {
		return nil, nil, err
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return nil, nil, translateFileManagerError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, nil, ErrFileManagerInvalidPath
	}
	file, err := os.Open(resolved)
	if err != nil {
		return nil, nil, translateFileManagerError(err)
	}
	return file, info, nil
}

func (m *FileManager) Delete(ctx context.Context, path string) error {
	cleaned, err := cleanFileManagerPath(path)
	if err != nil || cleaned == "" {
		return ErrFileManagerInvalidPath
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := guardFileManagerTraversal(m.root, fileManagerPublicPath(cleaned))
	if err != nil {
		return err
	}
	info, err := os.Lstat(target)
	if err != nil {
		return translateFileManagerError(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return ErrFileManagerInvalidPath
	}
	if info.IsDir() {
		if err := os.RemoveAll(target); err != nil {
			return translateFileManagerError(err)
		}
		return nil
	}
	if err := os.Remove(target); err != nil {
		return translateFileManagerError(err)
	}
	return nil
}

func (m *FileManager) resolveDirectory(dir string) (string, error) {
	cleaned, err := cleanFileManagerPath(dir)
	if err != nil {
		return "", err
	}
	if cleaned == "" {
		return "", nil
	}
	resolved, err := guardFileManagerTraversal(m.root, fileManagerPublicPath(cleaned))
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return "", translateFileManagerError(err)
	}
	if !info.IsDir() {
		return "", ErrFileManagerInvalidPath
	}
	return cleaned, nil
}

// ensureExistingAncestors validates the parent components that already exist so
// os.MkdirAll never creates directories through a symbolic link.
func (m *FileManager) ensureExistingAncestors(cleaned string) (string, error) {
	segments := strings.Split(cleaned, "/")
	current := m.root
	for _, segment := range segments[:len(segments)-1] {
		next := filepath.Join(current, segment)
		info, err := os.Lstat(next)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return current, nil
			}
			return "", translateFileManagerError(err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", ErrFileManagerInvalidPath
		}
		current = next
	}
	return current, nil
}

// guardFileManagerTraversal resolves an existing path under root and rejects
// symbolic links on any component so a shared directory cannot escape the root.
func guardFileManagerTraversal(root, publicPath string) (string, error) {
	cleaned := strings.TrimPrefix(publicPath, "/")
	current := root
	if cleaned == "" {
		return current, nil
	}
	for _, segment := range strings.Split(cleaned, "/") {
		current = filepath.Join(current, segment)
		info, err := os.Lstat(current)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", ErrFileManagerNotFound
			}
			return "", translateFileManagerError(err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", ErrFileManagerInvalidPath
		}
	}
	if relative, err := filepath.Rel(root, current); err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return "", ErrFileManagerInvalidPath
	}
	return current, nil
}

func cleanFileManagerPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsAny(trimmed, "\\\x00") || len(trimmed) > MaxFileManagerNameLength*MaxFileManagerDepth {
		return "", ErrFileManagerInvalidPath
	}
	segments := strings.Split(trimmed, "/")
	if len(segments) > MaxFileManagerDepth {
		return "", ErrFileManagerInvalidPath
	}
	for _, segment := range segments {
		if err := validateFileManagerName(segment); err != nil {
			return "", err
		}
	}
	return strings.Join(segments, "/"), nil
}

func validateFileManagerName(name string) error {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return ErrFileManagerInvalidPath
	}
	if strings.ContainsAny(name, "/\\") {
		return ErrFileManagerInvalidPath
	}
	if len(name) > MaxFileManagerNameLength {
		return ErrFileManagerInvalidPath
	}
	for _, character := range name {
		if character < 0x20 || character == 0x7f {
			return ErrFileManagerInvalidPath
		}
	}
	return nil
}

func joinFileManagerPath(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func fileManagerPublicPath(cleaned string) string {
	if cleaned == "" {
		return "/"
	}
	return "/" + cleaned
}

func translateFileManagerError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, os.ErrNotExist):
		return ErrFileManagerNotFound
	case errors.Is(err, os.ErrPermission):
		return ErrFileManagerInvalidPath
	case errors.Is(err, os.ErrExist):
		return ErrFileManagerConflict
	default:
		return err
	}
}
