package modelcatalog_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoTUIImports guards the package rule: internal/modelcatalog is
// server-side and must not import internal/tui/... (the parity test in
// parity_test.go is what binds the two copies; a production import would
// invert the dependency).
func TestNoTUIImports(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if strings.HasPrefix(path, "github.com/beardedparrott/orchicon/internal/tui") {
				t.Errorf("%s imports %s — modelcatalog must not depend on internal/tui", name, path)
			}
		}
	}
}
