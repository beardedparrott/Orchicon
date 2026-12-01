package overview

// opsdeck_section_detail_test.go — walking the Ops Deck with j, the detail pane describes the row under the
// cursor at EVERY step, section headers included. The operator's report: the pane "doesn't seem to always
// update … when you move the cursor down to each section" — a section header used to leave the previous
// item's detail on screen.

import (
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/tui/screens/screenkit"
)

func TestOpsDeckDetailFollowsTheCursorThroughEverySection(t *testing.T) {
	m, _ := opsModel(t, fakeSnapshot(), 160)
	sectionTitle := map[string]string{
		screenkit.GroupRowID(grpNeeds):    "Needs you",
		screenkit.GroupRowID(grpLive):     "Live runs",
		screenkit.GroupRowID(grpIncoming): "Incoming",
	}
	items := m.Base.SourceItems(srcOpsDeck)
	seenSections := 0
	for i := range items {
		if i > 0 {
			m = press(t, m, "j")
		}
		id, _ := m.opsSelectedID()
		title, _, _ := m.Base.DetailForTest()
		if want, ok := sectionTitle[id]; ok {
			seenSections++
			if title != want {
				t.Fatalf("on section %q the pane shows %q; want the section summary %q", screenkit.GroupCategoryID(id), title, want)
			}
			continue
		}
		wantTitle, _, _, _ := m.opsDetail(id)
		if title != wantTitle {
			t.Fatalf("on row %q the pane shows %q; want that row's detail %q", id, title, wantTitle)
		}
	}
	if seenSections != 3 {
		t.Fatalf("fixture: expected to cross 3 section headers, crossed %d", seenSections)
	}
}

func TestOpsDeckSectionSummaryListsItsRows(t *testing.T) {
	m, _ := opsModel(t, fakeSnapshot(), 160)
	_, fields, body := m.opsGroupDetail(srcOpsDeck, grpIncoming)
	if len(fields) == 0 || fields[0].Key != "incoming" {
		t.Fatalf("incoming summary fields = %+v", fields)
	}
	if !strings.Contains(body, "Ship the deck") {
		t.Fatalf("incoming summary should list its rows' breadcrumbs, got:\n%s", body)
	}
	if title, _, _ := m.opsGroupDetail("dashboard", grpLive); title != "" {
		t.Fatalf("another source's folder must not get an Ops Deck summary, got %q", title)
	}
}
