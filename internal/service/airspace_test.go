package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleAirspace = `* Sample OpenAir airspace
AC R
AN CTR TEST
AL SFC
AH 3500ft
DP 39:00:00 N 116:00:00 E
DC 5
`

func TestAirspaceServiceStoresMultipleFilesAndSelectsCurrent(t *testing.T) {
	storageDir := t.TempDir()
	airspace, err := NewAirspaceService(storageDir)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	ctx := context.Background()
	if _, err := airspace.Current(ctx); !errors.Is(err, ErrAirspaceNotFound) {
		t.Fatalf("current error = %v, want ErrAirspaceNotFound", err)
	}

	first, err := airspace.Add(ctx, "China Airspace.txt", strings.NewReader(sampleAirspace))
	if err != nil {
		t.Fatalf("add first file: %v", err)
	}
	sum := sha256.Sum256([]byte(sampleAirspace))
	if first.Filename != "China Airspace.txt" || first.SHA256 != hex.EncodeToString(sum[:]) || !first.Current {
		t.Fatalf("first file = %#v", first)
	}
	if first.SizeBytes != int64(len(sampleAirspace)) || first.UpdatedAt.IsZero() {
		t.Fatalf("first metadata = %#v", first)
	}

	secondContent := "AC R\nAN SECOND\nAL SFC\nAH 2000ft\n"
	if _, err := airspace.Add(ctx, "second.txt", strings.NewReader(secondContent)); err != nil {
		t.Fatalf("add second file: %v", err)
	}
	listing, err := airspace.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(listing.Files) != 2 || listing.Current == nil || listing.Current.Filename != "China Airspace.txt" {
		t.Fatalf("listing = %#v", listing)
	}

	selected, err := airspace.Select(ctx, "second.txt")
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if !selected.Current || selected.Filename != "second.txt" {
		t.Fatalf("selected = %#v", selected)
	}
	current, err := airspace.Current(ctx)
	if err != nil {
		t.Fatalf("current after select: %v", err)
	}
	if current.Filename != "second.txt" || string(current.Content) != secondContent {
		t.Fatalf("current = %#v", current.AirspaceFile)
	}

	reloaded, err := NewAirspaceService(storageDir)
	if err != nil {
		t.Fatalf("reload service: %v", err)
	}
	persisted, err := reloaded.Current(ctx)
	if err != nil {
		t.Fatalf("current after reload: %v", err)
	}
	if persisted.Filename != "second.txt" || string(persisted.Content) != secondContent {
		t.Fatalf("persisted current = %#v", persisted.AirspaceFile)
	}
}

func TestAirspaceServiceRejectsDuplicateAndKeepsFilesIndependent(t *testing.T) {
	airspace, err := NewAirspaceService(t.TempDir())
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	ctx := context.Background()
	if _, err := airspace.Add(ctx, "dataset.txt", strings.NewReader(sampleAirspace)); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := airspace.Add(ctx, "dataset.txt", strings.NewReader("AC R\nAN REPLACEMENT\n")); !errors.Is(err, ErrAirspaceExists) {
		t.Fatalf("duplicate add error = %v, want ErrAirspaceExists", err)
	}
	current, err := airspace.Current(ctx)
	if err != nil {
		t.Fatalf("current: %v", err)
	}
	if string(current.Content) != sampleAirspace {
		t.Fatal("duplicate upload overwrote the stored file")
	}
}

func TestAirspaceServiceDeletesFilesAndClearsCurrent(t *testing.T) {
	airspace, err := NewAirspaceService(t.TempDir())
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	ctx := context.Background()
	if _, err := airspace.Add(ctx, "one.txt", strings.NewReader(sampleAirspace)); err != nil {
		t.Fatalf("add one: %v", err)
	}
	if _, err := airspace.Add(ctx, "two.txt", strings.NewReader("AC R\nAN TWO\n")); err != nil {
		t.Fatalf("add two: %v", err)
	}
	if err := airspace.Delete(ctx, "two.txt"); err != nil {
		t.Fatalf("delete inactive file: %v", err)
	}
	if _, err := airspace.Open(ctx, "two.txt"); !errors.Is(err, ErrAirspaceNotFound) {
		t.Fatalf("open deleted file error = %v, want ErrAirspaceNotFound", err)
	}
	if err := airspace.Delete(ctx, "one.txt"); err != nil {
		t.Fatalf("delete current file: %v", err)
	}
	if _, err := airspace.Current(ctx); !errors.Is(err, ErrAirspaceNotFound) {
		t.Fatalf("current after deleting current file = %v, want ErrAirspaceNotFound", err)
	}
	if _, err := airspace.Select(ctx, "one.txt"); !errors.Is(err, ErrAirspaceNotFound) {
		t.Fatalf("select deleted file error = %v, want ErrAirspaceNotFound", err)
	}
}

func TestAirspaceServiceSanitizesFilename(t *testing.T) {
	airspace, err := NewAirspaceService(t.TempDir())
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	file, err := airspace.Add(context.Background(), "../../etc/evil.txt", strings.NewReader(sampleAirspace))
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if file.Filename != "evil.txt" {
		t.Fatalf("filename = %q, want evil.txt", file.Filename)
	}
	for _, name := range []string{"", "..", ".hidden.txt", "current.json"} {
		if _, err := airspace.Add(context.Background(), name, strings.NewReader(sampleAirspace)); !errors.Is(err, ErrInvalidAirspace) {
			t.Errorf("add %q error = %v, want ErrInvalidAirspace", name, err)
		}
	}
}

func TestAirspaceServiceRejectsEmptyAndBinaryContent(t *testing.T) {
	airspace, err := NewAirspaceService(t.TempDir())
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	for name, content := range map[string]string{
		"empty":        "",
		"whitespace":   "  \n\t\n",
		"binary":       "\x00\x01\x02\x03",
		"invalid utf8": "\xff\xfe\xfd",
	} {
		if _, err := airspace.Add(context.Background(), "airspace.txt", strings.NewReader(content)); !errors.Is(err, ErrInvalidAirspace) {
			t.Errorf("%s: error = %v, want ErrInvalidAirspace", name, err)
		}
	}
}

func TestAirspaceServiceRejectsOversizedContent(t *testing.T) {
	airspace, err := NewAirspaceService(t.TempDir())
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	oversized := strings.Repeat("A", int(MaxAirspaceSizeBytes)+1)
	if _, err := airspace.Add(context.Background(), "airspace.txt", strings.NewReader(oversized)); !errors.Is(err, ErrAirspaceTooLarge) {
		t.Fatalf("error = %v, want ErrAirspaceTooLarge", err)
	}
	if _, err := airspace.Current(context.Background()); !errors.Is(err, ErrAirspaceNotFound) {
		t.Fatalf("current error = %v, want ErrAirspaceNotFound", err)
	}
}

func TestAirspaceServiceMigratesLegacySingleFileLayout(t *testing.T) {
	storageDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(storageDir, legacyAirspaceDataName), []byte(sampleAirspace), 0o600); err != nil {
		t.Fatalf("write legacy data: %v", err)
	}
	metadata, err := json.Marshal(legacyAirspaceMetadata{Filename: "Legacy China.txt"})
	if err != nil {
		t.Fatalf("encode legacy metadata: %v", err)
	}
	if err := os.WriteFile(filepath.Join(storageDir, legacyAirspaceMetaName), metadata, 0o600); err != nil {
		t.Fatalf("write legacy metadata: %v", err)
	}

	airspace, err := NewAirspaceService(storageDir)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	current, err := airspace.Current(context.Background())
	if err != nil {
		t.Fatalf("current after migration: %v", err)
	}
	if current.Filename != "Legacy China.txt" || string(current.Content) != sampleAirspace {
		t.Fatalf("migrated current = %#v", current.AirspaceFile)
	}
	if _, err := os.Lstat(filepath.Join(storageDir, legacyAirspaceDataName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy data file still present: %v", err)
	}
	listing, err := airspace.List(context.Background())
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(listing.Files) != 1 || listing.Files[0].Filename != "Legacy China.txt" {
		t.Fatalf("listing after migration = %#v", listing)
	}
}
