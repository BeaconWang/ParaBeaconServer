package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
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

func TestAirspaceServicePublishesFileAndReloadsIt(t *testing.T) {
	storageDir := t.TempDir()
	airspace, err := NewAirspaceService(storageDir)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	if _, err := airspace.Current(context.Background()); !errors.Is(err, ErrAirspaceNotFound) {
		t.Fatalf("current error = %v, want ErrAirspaceNotFound", err)
	}

	snapshot, err := airspace.Replace(context.Background(), "China Airspace.txt", strings.NewReader(sampleAirspace))
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	sum := sha256.Sum256([]byte(sampleAirspace))
	if snapshot.Filename != "China Airspace.txt" {
		t.Errorf("filename = %q", snapshot.Filename)
	}
	if snapshot.SizeBytes != int64(len(sampleAirspace)) {
		t.Errorf("size = %d, want %d", snapshot.SizeBytes, len(sampleAirspace))
	}
	if snapshot.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("sha256 = %q", snapshot.SHA256)
	}
	if snapshot.UpdatedAt.IsZero() {
		t.Error("updated_at is zero")
	}
	if string(snapshot.Content) != sampleAirspace {
		t.Errorf("content = %q", string(snapshot.Content))
	}

	reloaded, err := NewAirspaceService(storageDir)
	if err != nil {
		t.Fatalf("reload service: %v", err)
	}
	stored, err := reloaded.Current(context.Background())
	if err != nil {
		t.Fatalf("current after reload: %v", err)
	}
	if string(stored.Content) != sampleAirspace || stored.Filename != snapshot.Filename || stored.SHA256 != snapshot.SHA256 {
		t.Fatalf("reloaded snapshot = %+v", stored.AirspaceFile)
	}
}

func TestAirspaceServiceReplacementDiscardsPreviousFile(t *testing.T) {
	airspace, err := NewAirspaceService(t.TempDir())
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	if _, err := airspace.Replace(context.Background(), "first.txt", strings.NewReader(sampleAirspace)); err != nil {
		t.Fatalf("first replace: %v", err)
	}
	replacement := "AC R\nAN SECOND\nAL SFC\nAH 2000ft\n"
	second, err := airspace.Replace(context.Background(), "", strings.NewReader(replacement))
	if err != nil {
		t.Fatalf("second replace: %v", err)
	}
	if second.Filename != "airspace.txt" {
		t.Errorf("filename = %q, want default", second.Filename)
	}
	current, err := airspace.Current(context.Background())
	if err != nil {
		t.Fatalf("current: %v", err)
	}
	if string(current.Content) != replacement {
		t.Errorf("content = %q, want replacement", string(current.Content))
	}
}

func TestAirspaceServiceSanitizesFilename(t *testing.T) {
	airspace, err := NewAirspaceService(t.TempDir())
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	snapshot, err := airspace.Replace(context.Background(), "../../etc/evil.txt", strings.NewReader(sampleAirspace))
	if err != nil {
		t.Fatalf("replace: %v", err)
	}
	if snapshot.Filename != "evil.txt" {
		t.Fatalf("filename = %q, want evil.txt", snapshot.Filename)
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
		if _, err := airspace.Replace(context.Background(), "airspace.txt", strings.NewReader(content)); !errors.Is(err, ErrInvalidAirspace) {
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
	if _, err := airspace.Replace(context.Background(), "airspace.txt", strings.NewReader(oversized)); !errors.Is(err, ErrAirspaceTooLarge) {
		t.Fatalf("error = %v, want ErrAirspaceTooLarge", err)
	}
	if _, err := airspace.Current(context.Background()); !errors.Is(err, ErrAirspaceNotFound) {
		t.Fatalf("current error = %v, want ErrAirspaceNotFound", err)
	}
}
