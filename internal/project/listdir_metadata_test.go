package project

import (
	"os"
	"path/filepath"
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

func TestListDirectoryPopulatesMetadata(t *testing.T) {
	root := t.TempDir()
	textBytes := []byte("# hello\n")
	binBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0x01}

	if err := os.WriteFile(filepath.Join(root, "text.md"), textBytes, 0o644); err != nil {
		t.Fatalf("write text.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), binBytes, 0o644); err != nil {
		t.Fatalf("write bin.dat: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}

	_, _, entries, err := listDirectory(root, "")
	if err != nil {
		t.Fatalf("listDirectory: %v", err)
	}
	byName := make(map[string]*apiv1.FileTreeEntry, len(entries))
	for _, e := range entries {
		byName[e.Name] = e
	}

	textEntry := byName["text.md"]
	if textEntry == nil {
		t.Fatal("missing text.md entry")
	}
	if textEntry.IsDir || textEntry.IsBinary || textEntry.Size != int64(len(textBytes)) || textEntry.ModifiedAt == nil {
		t.Errorf("unexpected text.md metadata: %+v", textEntry)
	}

	binEntry := byName["bin.dat"]
	if binEntry == nil {
		t.Fatal("missing bin.dat entry")
	}
	if binEntry.IsDir || !binEntry.IsBinary || binEntry.Size != int64(len(binBytes)) || binEntry.ModifiedAt == nil {
		t.Errorf("unexpected bin.dat metadata: %+v", binEntry)
	}

	subEntry := byName["sub"]
	if subEntry == nil {
		t.Fatal("missing sub entry")
	}
	if !subEntry.IsDir || subEntry.IsBinary || subEntry.Size != 0 || subEntry.ModifiedAt == nil {
		t.Errorf("unexpected sub metadata: %+v", subEntry)
	}
}
