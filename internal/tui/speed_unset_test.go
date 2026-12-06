package tui

// speed_unset_test.go — AC7 at the shell level: a conversation with nothing measured is TOLD
// `speed —`. The composer does not go quiet.
//
// WHY THIS IS A BUG AND NOT A MISSING FEATURE. The speed figures are pushed into the dock as the
// shared formatter's segments. When GetSpeedSummary answers with no groups — the ordinary state for a
// fresh conversation, for an adapter that records no timings, and for a read that failed — a first
// version left the segments nil, and the dock's "no segments, no rows" rule then painted NOTHING. A
// composer that says nothing about speed is indistinguishable from a composer whose speed figures were
// never wired up, so the operator cannot tell "this model has no measured turns" from "this feature is
// broken". The em dash is the claim; its absence is not a claim.
//
// The GUI already gets this right (AskSpeedStats renders SPEED_UNSET for an empty summary), and the
// two clients are required to show the SAME numbers for the same session — which includes the same
// absence of them.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/tui/chat"
	"github.com/beardedparrott/orchicon/internal/tui/client"
	"github.com/beardedparrott/orchicon/internal/tui/config"
	"github.com/beardedparrott/orchicon/internal/tui/screens/overview"
)

// unsetSpeedGateway answers the composer's two reads with nothing measured: one usage row (so the
// token and cost figures exist) and NO speed groups (nothing timed).
type unsetSpeedGateway struct {
	apiv1connect.UnimplementedAIGatewayServiceHandler
	// groups is what GetSpeedSummary returns; nil means "nothing measured".
	groups []*apiv1.SpeedSummary
	// calls records the session id each speed read was scoped to, so a test can prove the composer
	// actually asked (and asked for the right conversation).
	calls chan string
}

func (g *unsetSpeedGateway) GetUsage(context.Context, *connect.Request[apiv1.GetUsageRequest]) (*connect.Response[apiv1.GetUsageResponse], error) {
	return connect.NewResponse(&apiv1.GetUsageResponse{Records: []*apiv1.UsageRecord{
		{Id: "u1", SessionId: "conv-1", Provider: "anthropic", Model: "claude-x",
			PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150, CostUsd: 0.001},
	}}), nil
}

func (g *unsetSpeedGateway) GetSpeedSummary(_ context.Context, req *connect.Request[apiv1.GetSpeedSummaryRequest]) (*connect.Response[apiv1.GetSpeedSummaryResponse], error) {
	if g.calls != nil {
		select {
		case g.calls <- req.Msg.GetSessionId():
		default:
		}
	}
	return connect.NewResponse(&apiv1.GetSpeedSummaryResponse{Groups: g.groups}), nil
}

// failingSpeedGateway is the same state reached another way: the speed read itself failed.
type failingSpeedGateway struct {
	apiv1connect.UnimplementedAIGatewayServiceHandler
}

func (failingSpeedGateway) GetUsage(context.Context, *connect.Request[apiv1.GetUsageRequest]) (*connect.Response[apiv1.GetUsageResponse], error) {
	return connect.NewResponse(&apiv1.GetUsageResponse{Records: []*apiv1.UsageRecord{
		{Id: "u1", SessionId: "conv-1", Provider: "anthropic", Model: "claude-x",
			PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150, CostUsd: 0.001},
	}}), nil
}

func (failingSpeedGateway) GetSpeedSummary(context.Context, *connect.Request[apiv1.GetSpeedSummaryRequest]) (*connect.Response[apiv1.GetSpeedSummaryResponse], error) {
	return nil, connect.NewError(connect.CodeUnavailable, errSpeedReadFailed)
}

type speedReadErr struct{}

func (*speedReadErr) Error() string { return "speed read unavailable" }

var errSpeedReadFailed = &speedReadErr{}

// speedApp is an App whose AI Gateway is served by a stub over a real Connect handler, so the read
// goes through the real client stack rather than a hand-built message. m.chat is left nil so
// currentAskModel() falls back to askDefaultModel — no conversation-list plumbing is needed.
func speedApp(t *testing.T, gw apiv1connect.AIGatewayServiceHandler) *App {
	t.Helper()
	mux := http.NewServeMux()
	p, h := apiv1connect.NewAIGatewayServiceHandler(gw)
	mux.Handle(p, h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cl := client.NewWithHTTPClient(client.Options{BaseURL: srv.URL}, srv.Client())
	m := NewApp(cl, &config.Profile{Name: "default", URL: srv.URL}, "v0")
	m.width, m.height = 120, 40
	m.RegisterScreen(TabAsk, &stubScreen{id: "ask"})
	m.SwitchTo(TabAsk)
	m.chatConvID = "conv-1"
	m.askDefaultModel = "opencode/anthropic/claude-x"
	return m
}

// runRefresh runs the metrics read to completion, exactly as the runtime would: the command produces
// one message, and applyMetrics installs it.
func runRefresh(t *testing.T, m *App) {
	t.Helper()
	cmd := m.refreshMetrics()
	if cmd == nil {
		t.Fatal("refreshMetrics returned no command — the composer never asked the plane")
	}
	msg, ok := cmd().(metricsMsg)
	if !ok {
		t.Fatalf("refreshMetrics produced %T, want metricsMsg", cmd())
	}
	m.applyMetrics(msg)
}

// TestSpeedUnsetPaintsEmDashIsTheEmptyGroupState is AC7 through the real read path: an empty group
// list lands in the dock as the shared formatter's unset row, not as silence.
func TestSpeedUnsetPaintsEmDashIsTheEmptyGroupState(t *testing.T) {
	gw := &unsetSpeedGateway{calls: make(chan string, 4)}
	m := speedApp(t, gw)

	runRefresh(t, m)

	want := overview.FormatSpeedSegments(nil)
	if got := m.metrics.speedSegs; len(got) != len(want) || got[0] != want[0] {
		t.Fatalf("an empty group list must give the formatter's unset segments, got %q want %q", got, want)
	}
	if m.metrics.speedThin {
		t.Error("an unset summary is NOT thin — 'no data' and 'one indicative sample' are different claims")
	}

	m.syncComposerStats()
	v := m.dock.View()
	if !strings.Contains(v, "speed \u2014") {
		t.Fatalf("the composer painted no em dash for a conversation with nothing measured:\n%s", v)
	}
	if strings.Contains(v, "0 tok/s") {
		t.Errorf("the unset state rendered a zero rate:\n%s", v)
	}
	// The dock must RESERVE the row it paints, or the shell clips the box.
	if m.dock.SpeedRows() != 1 {
		t.Errorf("the unset row claims %d line(s), want 1", m.dock.SpeedRows())
	}

	select {
	case sid := <-gw.calls:
		if sid != "conv-1" {
			t.Errorf("GetSpeedSummary was scoped to %q, want the open conversation", sid)
		}
	default:
		t.Error("the composer never asked the plane for the speed summary")
	}
}

// TestSpeedUnsetSurvivesAFailedRead covers the second route to the same state: the read failed, so the
// figures are unknown. The composer says so with the em dash and keeps the tokens and cost it did read
// — a speed outage must not blank the whole strip.
func TestSpeedUnsetSurvivesAFailedRead(t *testing.T) {
	m := speedApp(t, failingSpeedGateway{})

	runRefresh(t, m)

	if !m.metrics.speedLoaded {
		t.Error("a failed speed read must still mark the figures resolved, or the composer waits forever")
	}
	m.syncComposerStats()
	v := m.dock.View()
	if !strings.Contains(v, "speed \u2014") {
		t.Fatalf("a failed speed read painted no em dash:\n%s", v)
	}
	if !strings.Contains(v, "tok") {
		t.Errorf("the failed speed read took the rest of the strip with it:\n%s", v)
	}
}

// TestSpeedFromGroupsIsTheFormatterIsTheOnlyRule keeps the selection rule honest: whatever the plane
// returns, the composer's figures are the shared formatter's output for the group — never a
// re-derivation. This is the exact function refreshMetrics now calls, so it is the seam the bug lived
// in and the seam the fix belongs on.
func TestSpeedFromGroupsIsTheFormatterIsTheOnlyRule(t *testing.T) {
	cases := []struct {
		name string
		in   []*apiv1.SpeedSummary
	}{
		{"no groups at all", nil},
		{"a group that measured nothing", []*apiv1.SpeedSummary{{Samples: 0}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, thin := speedFromGroups(c.in)
			want := overview.FormatSpeedSegments(nil)
			if strings.Join(got, " \u00b7 ") != strings.Join(want, " \u00b7 ") {
				t.Errorf("speedFromGroups = %q, want the formatter's unset %q", got, want)
			}
			if thin {
				t.Error("unset must not be flagged thin")
			}
		})
	}

	// A measured group renders the formatter's figures, and the low-sample flag follows the count.
	three := 3.0
	measured := &apiv1.SpeedSummary{Samples: 1, AvgDecodeTps: &three}
	segs, thin := speedFromGroups([]*apiv1.SpeedSummary{measured})
	if strings.Join(segs, " \u00b7 ") != strings.Join(overview.FormatSpeedSegments(measured), " \u00b7 ") {
		t.Errorf("a measured group rendered %q, want the formatter's %q", segs, overview.FormatSpeedSegments(measured))
	}
	if !thin {
		t.Error("one sample is below the low-sample threshold and must be flagged")
	}
}

// TestSpeedUnsetRowReservesGeometry is the layout half of AC7 at the dock: the unset row is a real
// wrapped row, so it counts in Lines() and never pushes the input box or controls off-screen.
func TestSpeedUnsetRowReservesGeometry(t *testing.T) {
	m, _ := newAskApp(t)
	m.chatConvID = "conv-1"
	m.conversations = []chat.Conversation{{ID: "conv-1", ModelRef: "opencode/anthropic/claude-x"}}
	m.metrics = sessionMetrics{have: true, model: m.currentAskModel(), speedSegs: overview.FormatSpeedSegments(nil), speedLoaded: true}
	m.syncComposerStats()

	if m.dock.SpeedRows() != 1 {
		t.Errorf("the unset row claims %d line(s), want 1", m.dock.SpeedRows())
	}
	if !strings.Contains(m.dock.View(), "speed \u2014") {
		t.Errorf("the composer painted no em dash:\n%s", m.dock.View())
	}
}
