// mapping_test.go — AC1: every event type in MappedEventTypes must be a string actually emitted by
// a producer in internal/ (non-test code), and every class in AllClasses must appear in doc.go's
// mapping table with the stalled class marked as having no event.
package notifier

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMappedEventTypesAreEmitted(t *testing.T) {
	// internal/ root, resolved from this file's directory.
	internalRoot := filepath.Join("..", "..")
	abs, err := filepath.Abs(internalRoot)
	if err != nil {
		t.Fatalf("resolve internal root: %v", err)
	}

	// Every .go file under internal/ except tests and this package (the mapping lives here).
	var files []string
	err = filepath.WalkDir(abs, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "notifier" {
				// The mapping's own package: its doc.go/comments would self-validate the literals.
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, "_test.go") || !strings.HasSuffix(path, ".go") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal: %v", err)
	}
	blob := &strings.Builder{}
	for _, f := range files {
		raw, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatalf("read %s: %v", f, rerr)
		}
		blob.Write(raw)
		blob.WriteByte('\n')
	}
	src := blob.String()

	for eventType := range MappedEventTypes {
		if eventType == "" || !strings.Contains(src, `"`+eventType+`"`) {
			t.Errorf("mapped event type %q is not emitted as a quoted literal anywhere in internal/ (non-test)", eventType)
		}
	}

	// Every class appears in doc.go's table, and the stalled row says NONE.
	docRaw, err := os.ReadFile(filepath.Join(abs, "channels", "notifier", "doc.go"))
	if err != nil {
		t.Fatalf("read doc.go: %v", err)
	}
	doc := string(docRaw)
	for _, c := range AllClasses {
		if !strings.Contains(doc, "| "+string(c)) {
			t.Errorf("class %q missing from doc.go's mapping/preset table", c)
		}
	}
	if !strings.Contains(doc, "NONE — no event today") {
		t.Error("doc.go must state that the stalled class has no event today")
	}
}
