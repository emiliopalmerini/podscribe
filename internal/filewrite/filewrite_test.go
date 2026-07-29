package filewrite

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAtomicCreatesAndReplacesCompleteFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "output.txt")
	if err := WriteAtomic(path, []byte("first\n"), 0o640, false); err != nil {
		t.Fatalf("WriteAtomic(create) error = %v", err)
	}
	if err := WriteAtomic(path, []byte("replacement\n"), 0o600, true); err != nil {
		t.Fatalf("WriteAtomic(replace) error = %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if string(got) != "replacement\n" {
		t.Fatalf("output = %q, want replacement", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat output: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("permissions = %o, want 0600", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read output directory: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "output.txt" {
		t.Fatalf("directory entries = %+v, want only output.txt", entries)
	}
}

func TestAtomicRefusesToReplaceExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "output.txt")
	if err := os.WriteFile(path, []byte("keep\n"), 0o644); err != nil {
		t.Fatalf("write existing output: %v", err)
	}

	err := WriteAtomic(path, []byte("replace\n"), 0o644, false)
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("WriteAtomic() error = %v, want os.ErrExist", err)
	}
	got, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatalf("read existing output: %v", readErr)
	}
	if string(got) != "keep\n" {
		t.Fatalf("existing output = %q, want unchanged content", got)
	}
}
