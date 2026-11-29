package project

import (
	"bytes"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
)

func setupHermeticEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	return home
}

func assertCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %v, got nil", want)
	}
	if got := connect.CodeOf(err); got != want {
		t.Fatalf("connect.CodeOf(err) = %v, want %v (err=%v)", got, want, err)
	}
}

func TestReadProjectFileRelativeAndAbsolute(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	want := []byte("{\"a\":1}\n")
	cfgPath := filepath.Join(root, "cfg.json")
	if err := os.WriteFile(cfgPath, want, 0o644); err != nil {
		t.Fatalf("write cfg.json: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".orchicon"), 0o755); err != nil {
		t.Fatalf("mkdir .orchicon: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".orchicon", "verify"), []byte("go test ./...\n"), 0o644); err != nil {
		t.Fatalf("write .orchicon/verify: %v", err)
	}

	wantMIME := mime.TypeByExtension(".json")
	if wantMIME == "" {
		t.Fatal("expected Go built-in mime table to know .json")
	}

	for _, tc := range []struct {
		name string
		path string
	}{
		{"relative", "cfg.json"},
		{"absolute", cfgPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := readProjectFile(root, tc.path)
			if err != nil {
				t.Fatalf("readProjectFile(%q) failed: %v", tc.path, err)
			}
			if !bytes.Equal(resp.Content, want) {
				t.Errorf("Content = %q, want %q", resp.Content, want)
			}
			if resp.Size != int64(len(want)) {
				t.Errorf("Size = %d, want %d", resp.Size, len(want))
			}
			if resp.ModifiedAt == nil {
				t.Error("ModifiedAt is nil")
			}
			if resp.IsBinary {
				t.Error("IsBinary = true, want false")
			}
			if resp.Truncated {
				t.Error("Truncated = true, want false")
			}
			if resp.MediaType != wantMIME {
				t.Errorf("MediaType = %q, want %q", resp.MediaType, wantMIME)
			}
		})
	}

	// Repo-local .orchicon/verify must remain readable.
	if resp, err := readProjectFile(root, ".orchicon/verify"); err != nil {
		t.Fatalf("reading repo-local .orchicon/verify failed: %v", err)
	} else if string(resp.Content) != "go test ./...\n" {
		t.Errorf("verify content = %q", resp.Content)
	}
}

func TestReadProjectFileFromListedPath(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	want := []byte("{\"listed\":true}\n")
	if err := os.WriteFile(filepath.Join(root, "cfg.json"), want, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, _, entries, err := listDirectory(root, "")
	if err != nil {
		t.Fatalf("listDirectory: %v", err)
	}
	var cfgEntryPath string
	for _, e := range entries {
		if e.Name == "cfg.json" {
			cfgEntryPath = e.Path
		}
	}
	if cfgEntryPath == "" {
		t.Fatal("cfg.json not found in listDirectory output")
	}
	resp, err := readProjectFile(root, cfgEntryPath)
	if err != nil {
		t.Fatalf("readProjectFile(%q) failed: %v", cfgEntryPath, err)
	}
	if !bytes.Equal(resp.Content, want) {
		t.Errorf("Content = %q, want %q", resp.Content, want)
	}
}

func TestReadProjectFileContainment(t *testing.T) {
	setupHermeticEnv(t)
	parent := t.TempDir()
	root := filepath.Join(parent, "proj")
	outsideDir := filepath.Join(parent, "outside")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatalf("mkdir outside: %v", err)
	}
	secretFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(secretFile, []byte("top-secret"), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	if err := os.Symlink(secretFile, filepath.Join(root, "link")); err != nil {
		t.Fatalf("symlink file: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(root, "ld")); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}

	cases := []struct {
		name string
		path string
	}{
		{"traversal", "../outside/secret.txt"},
		{"absolute_outside", secretFile},
		{"symlink_file", "link"},
		{"symlink_dir", "ld/secret.txt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readProjectFile(root, tc.path)
			if err == nil {
				t.Fatalf("expected refusal for %q, got nil", tc.path)
			}
			code := connect.CodeOf(err)
			if code != connect.CodeInvalidArgument && code != connect.CodeNotFound {
				t.Errorf("code = %v, want InvalidArgument or NotFound (err=%v)", code, err)
			}
			if strings.Contains(err.Error(), outsideDir) {
				t.Errorf("error leaked outsideDir %q: %v", outsideDir, err)
			}
			if strings.Contains(err.Error(), root) {
				t.Errorf("error leaked root %q: %v", root, err)
			}
		})
	}
}

func TestReadProjectFileProtectedProjectRoot(t *testing.T) {
	home := setupHermeticEnv(t)
	if err := os.MkdirAll(filepath.Join(home, ".local"), 0o755); err != nil {
		t.Fatalf("mkdir .local: %v", err)
	}
	normalProj := filepath.Join(home, "projects", "p")
	if err := os.MkdirAll(normalProj, 0o755); err != nil {
		t.Fatalf("mkdir normalProj: %v", err)
	}
	if err := os.WriteFile(filepath.Join(normalProj, "a.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("write a.json: %v", err)
	}

	for _, tc := range []struct {
		name string
		dir  string
	}{
		{"home", home},
		{"fs_root", "/"},
		{"contains_state_root", filepath.Join(home, ".local")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readProjectFile(tc.dir, "anything")
			assertCode(t, err, connect.CodeFailedPrecondition)
		})
	}

	t.Run("normal_project_under_home", func(t *testing.T) {
		resp, err := readProjectFile(normalProj, "a.json")
		if err != nil {
			t.Fatalf("normal project under $HOME was refused: %v", err)
		}
		if string(resp.Content) != "{}" {
			t.Errorf("Content = %q, want {}", resp.Content)
		}
	})
}

func TestReadProjectFileStateRoots(t *testing.T) {
	home := setupHermeticEnv(t)
	xdgData := t.TempDir()

	for _, tc := range []struct {
		name    string
		xdgData string
		projDir string
	}{
		{"dot_orchicon", "", filepath.Join(home, ".orchicon", "proj")},
		{"local_share_orchicon", "", filepath.Join(home, ".local", "share", "orchicon", "proj")},
		{"xdg_data_home_orchicon", xdgData, filepath.Join(xdgData, "orchicon", "proj")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_DATA_HOME", tc.xdgData)
			if err := os.MkdirAll(tc.projDir, 0o755); err != nil {
				t.Fatalf("mkdir %s: %v", tc.projDir, err)
			}
			if err := os.WriteFile(filepath.Join(tc.projDir, "f.json"), []byte("{}"), 0o644); err != nil {
				t.Fatalf("write f.json: %v", err)
			}
			_, err := readProjectFile(tc.projDir, "f.json")
			assertCode(t, err, connect.CodeInvalidArgument)
		})
	}
}

func TestReadProjectFileBinary(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()

	binData := []byte("abc\x00def")
	if err := os.WriteFile(filepath.Join(root, "bin.dat"), binData, 0o644); err != nil {
		t.Fatalf("write bin.dat: %v", err)
	}
	resp, err := readProjectFile(root, "bin.dat")
	if err != nil {
		t.Fatalf("readProjectFile(bin.dat): %v", err)
	}
	if !resp.IsBinary {
		t.Error("IsBinary = false, want true")
	}
	if len(resp.Content) != 0 {
		t.Errorf("len(Content) = %d, want 0", len(resp.Content))
	}
	if resp.Truncated {
		t.Error("Truncated = true, want false")
	}
	if resp.Size != int64(len(binData)) {
		t.Errorf("Size = %d, want %d", resp.Size, len(binData))
	}

	// NUL byte after sniffBytes must not trigger binary classification.
	lateNul := append(bytes.Repeat([]byte("a"), sniffBytes+10), 0)
	if err := os.WriteFile(filepath.Join(root, "late.txt"), lateNul, 0o644); err != nil {
		t.Fatalf("write late.txt: %v", err)
	}
	respLate, err := readProjectFile(root, "late.txt")
	if err != nil {
		t.Fatalf("readProjectFile(late.txt): %v", err)
	}
	if respLate.IsBinary {
		t.Error("IsBinary = true for NUL beyond sniffBytes, want false")
	}
	if !bytes.Equal(respLate.Content, lateNul) {
		t.Errorf("Content length = %d, want %d", len(respLate.Content), len(lateNul))
	}
}

func TestReadProjectFileOversize(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()

	oversize := bytes.Repeat([]byte("a"), maxReadBytes+1234)
	if err := os.WriteFile(filepath.Join(root, "big.txt"), oversize, 0o644); err != nil {
		t.Fatalf("write big.txt: %v", err)
	}
	resp, err := readProjectFile(root, "big.txt")
	if err != nil {
		t.Fatalf("readProjectFile(big.txt): %v", err)
	}
	if !resp.Truncated {
		t.Error("Truncated = false, want true")
	}
	if len(resp.Content) != maxReadBytes {
		t.Errorf("len(Content) = %d, want %d", len(resp.Content), maxReadBytes)
	}
	if resp.Size != int64(len(oversize)) {
		t.Errorf("Size = %d, want %d", resp.Size, len(oversize))
	}

	exact := bytes.Repeat([]byte("b"), maxReadBytes)
	if err := os.WriteFile(filepath.Join(root, "exact.txt"), exact, 0o644); err != nil {
		t.Fatalf("write exact.txt: %v", err)
	}
	respExact, err := readProjectFile(root, "exact.txt")
	if err != nil {
		t.Fatalf("readProjectFile(exact.txt): %v", err)
	}
	if respExact.Truncated {
		t.Error("Truncated = true for exact maxReadBytes, want false")
	}
	if len(respExact.Content) != maxReadBytes {
		t.Errorf("len(Content) = %d, want %d", len(respExact.Content), maxReadBytes)
	}
	if respExact.Size != maxReadBytes {
		t.Errorf("Size = %d, want %d", respExact.Size, maxReadBytes)
	}
}

func TestReadProjectFileErrors(t *testing.T) {
	setupHermeticEnv(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "subdir"), 0o755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}

	t.Run("empty_project_dir", func(t *testing.T) {
		_, err := readProjectFile("", "x")
		assertCode(t, err, connect.CodeFailedPrecondition)
	})
	t.Run("empty_path", func(t *testing.T) {
		_, err := readProjectFile(root, "   ")
		assertCode(t, err, connect.CodeInvalidArgument)
	})
	t.Run("missing_file", func(t *testing.T) {
		_, err := readProjectFile(root, "does-not-exist.txt")
		assertCode(t, err, connect.CodeNotFound)
	})
	t.Run("directory", func(t *testing.T) {
		_, err := readProjectFile(root, "subdir")
		assertCode(t, err, connect.CodeInvalidArgument)
	})
	t.Run("fifo_non_blocking", func(t *testing.T) {
		fifoPath := filepath.Join(root, "pipe.fifo")
		if err := syscall.Mkfifo(fifoPath, 0o644); err != nil {
			t.Skipf("mkfifo unsupported: %v", err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := readProjectFile(root, "pipe.fifo")
			done <- err
		}()
		select {
		case err := <-done:
			assertCode(t, err, connect.CodeInvalidArgument)
		case <-time.After(5 * time.Second):
			t.Fatal("readProjectFile blocked on FIFO")
		}
	})
}
