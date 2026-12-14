// commands_test.go — pure render half of the slash-command router (Messaging epic, task 6/11):
// the model-page render (AC5 filter/page/✓/Use) and the pinned degraded-warning text (AC6).
// The DB-backed command flows live in commands_db_test.go.
package messaging

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/beardedparrott/orchicon/internal/modelcatalog"
)

// cmdTestModels builds 40 models, 18 of which contain "deep" (the AC5 fixture shape).
func cmdTestModels() []modelcatalog.Model {
	var models []modelcatalog.Model
	for i := 1; i <= 18; i++ {
		id := "deep-" + strconv.Itoa(i)
		models = append(models, modelcatalog.Model{ID: id, Label: id, ContextTokens: 200000, Reasoning: i%2 == 0})
	}
	for i := 19; i <= 40; i++ {
		id := "plain-" + strconv.Itoa(i)
		models = append(models, modelcatalog.Model{ID: id, Label: id})
	}
	return models
}

// TestModelListRender (AC5): filtering to "deep" pages at 15, shows a Next button and ✓ on the
// current model's row.
func TestModelListRender(t *testing.T) {
	b := &Bridge{}
	text, btns := b.renderModelPageText("opencode", "opencode-go", "deep", 1, cmdTestModels(), false,
		"opencode/opencode-go/deep-3", map[string]bool{})

	if !strings.Contains(text, "page 1/2") {
		t.Fatalf("header missing page 1/2: %q", text)
	}
	rows := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "`deep-") {
			rows++
		}
	}
	if rows != 15 {
		t.Fatalf("filtered rows on page 1 = %d, want 15", rows)
	}
	var currentMarked bool
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, "`deep-3`") && strings.Contains(line, "✓") {
			currentMarked = true
		}
	}
	if !currentMarked {
		t.Fatal("no ✓ marker on the current model row")
	}
	var hasUse, hasNext bool
	for _, pb := range btns {
		if pb.extra == "model use opencode/opencode-go/deep-1" {
			hasUse = true
		}
		if strings.HasPrefix(pb.extra, "model list opencode/opencode-go") && strings.HasSuffix(pb.extra, " #2") {
			hasNext = true
		}
	}
	if !hasUse {
		t.Fatal("no Use button for a filtered model")
	}
	if !hasNext {
		t.Fatal("no Next ▶ button on page 1 of 2")
	}
}

// TestDegradedWarning (AC6): the incomplete-list warning is the exact text the work item pins.
func TestDegradedWarning(t *testing.T) {
	if degradedWarning != "⚠ List may be incomplete (live check failed, showing the built-in catalog)" {
		t.Fatalf("degradedWarning = %q, want the pinned text", degradedWarning)
	}
}

// TestBridgeRunStartsFullsendSweeper asserts Bridge.Run starts the fullsend expiry sweeper
// (review finding: fullsend never expired in production because Run never launched fullsendLoop).
func TestBridgeRunStartsFullsendSweeper(t *testing.T) {
	b := NewBridge(BridgeOptions{
		Log:                   discardLog(),
		WorkerInterval:        time.Hour, // keep worker/poller quiet; only the sweeper must fire
		PollInterval:          time.Hour,
		FullsendSweepInterval: 10 * time.Millisecond,
	})
	fired := make(chan struct{}, 4)
	b.sweepHook = func(ctx context.Context) { fired <- struct{}{} }
	ctx, cancel := context.WithCancel(context.Background())
	go b.Run(ctx)
	select {
	case <-fired:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("Bridge.Run never fired the fullsend sweeper")
	}
	cancel()
}
