package kit2

// detail_order_test.go — the detail pane follows the CURSOR, not the order replies happen to arrive in.
//
// Operator report on the Ops Deck: "It doesn't seem to always update the detail pane on the fly when you
// move the cursor down to each section." Two causes, both here:
//   1. every j/k fires its detail load as its own async command, and the reply handler applied whatever
//      arrived — so after a quick j-j the OLDER reply could land last and repaint a row the cursor had left;
//   2. a FOLDER (section) row loaded nothing, so the pane kept the previous item's detail on screen.

import (
	"context"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/beardedparrott/orchicon/internal/tui/screens/screenkit"
)

func orderHarness(t *testing.T) *Base {
	t.Helper()
	b := &Base{}
	b.HideSources = true
	b.SetSize(120, 40)
	b.AddSource("ops-deck", "Ops Deck", func(ctx context.Context, pageToken string) ([]Item, string, error) {
		return nil, "", nil
	})
	b.SetDetail(func(ctx context.Context, src, id string) (string, []Field, string, error) {
		return "detail " + id, nil, "", nil
	})
	b.SelectSource("ops-deck")
	folder := screenkit.GroupRowID("ops-live")
	b.LoadItems("ops-deck", []Item{
		{ID: "a", Title: "A"},
		{ID: folder, Title: "LIVE", HasChildren: true},
		{ID: "b", Title: "B", Depth: 1, Parent: folder},
		{ID: "c", Title: "C", Depth: 1, Parent: folder},
	}, "")
	b.ClearDetail()
	return b
}

func moveTo(t *testing.T, b *Base, id string) {
	t.Helper()
	for i := 0; i < 10 && b.curTable().SelectedID() != id; i++ {
		b.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	if got := b.curTable().SelectedID(); got != id {
		t.Fatalf("could not move the cursor to %q (on %q)", id, got)
	}
}

// A reply OLDER than the latest request is dropped, so a late reply cannot repaint a row the cursor left.
func TestDetailRepliesOutOfOrderKeepTheLatest(t *testing.T) {
	b := orderHarness(t)
	moveTo(t, b, "b")
	older := b.DetailFetchForTest() // request #1, for "b"
	moveTo(t, b, "c")
	newer := b.DetailFetchForTest() // request #2, for "c"

	b.DeliverMsgForTest(newer)
	b.DeliverMsgForTest(older) // arrives LAST, as a slow reply can
	if got := b.detail.Title; got != "detail c" {
		t.Fatalf("pane shows %q after an out-of-order reply; want the cursor's row %q", got, "detail c")
	}
	if got := b.DetailID(); got != "c" {
		t.Fatalf("DetailID = %q, want c", got)
	}
}

// An unsequenced (synchronous) injection is still applied, so existing direct deliveries keep working.
func TestUnsequencedDetailStillApplies(t *testing.T) {
	b := orderHarness(t)
	moveTo(t, b, "b")
	_ = b.DetailFetchForTest()
	b.DeliverDetailForTest("ops-deck", "x", "injected", "", nil)
	if got := b.detail.Title; got != "injected" {
		t.Fatalf("an unsequenced payload was dropped: pane shows %q", got)
	}
}

// With SetGroupDetail, landing on a section row describes the SECTION instead of leaving the previous item.
func TestGroupDetailDescribesTheSection(t *testing.T) {
	b := orderHarness(t)
	var gotSrc, gotGroup string
	b.SetGroupDetail(func(src, groupID string) (string, []Field, string) {
		gotSrc, gotGroup = src, groupID
		return "Live runs", []Field{{Key: "live runs", Value: "2"}}, ""
	})
	// Show an item first, so a stale pane would be visible.
	b.DeliverMsgForTest(b.DetailFetchForTest())
	if got := b.detail.Title; got != "detail a" {
		t.Fatalf("fixture: want the first item's detail, got %q", got)
	}
	moveTo(t, b, screenkit.GroupRowID("ops-live"))
	msg := b.DetailFetchForTest()
	if msg == nil {
		t.Fatal("a section row produced no detail with SetGroupDetail set")
	}
	b.DeliverMsgForTest(msg)
	if got := b.detail.Title; got != "Live runs" {
		t.Fatalf("pane shows %q on the LIVE section; want the section summary", got)
	}
	if gotSrc != "ops-deck" || gotGroup != "ops-live" {
		t.Fatalf("group detail called with (%q, %q), want (ops-deck, ops-live)", gotSrc, gotGroup)
	}
}

// Without SetGroupDetail a folder row still asks for nothing — the historic behaviour other screens rely on.
func TestFolderWithoutGroupDetailStillLoadsNothing(t *testing.T) {
	b := orderHarness(t)
	moveTo(t, b, screenkit.GroupRowID("ops-live"))
	if msg := b.DetailFetchForTest(); msg != nil {
		t.Fatalf("a folder row requested detail without SetGroupDetail: %#v", msg)
	}
}
