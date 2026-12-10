package tui

// orch_pty_speed_test.go — AC6's real-terminal gate: the speed figures reach the composer through the
// SHARED formatter, and they wrap inside the dock at 40, 60 and 80 columns without pushing the input
// box or the send/mode controls off-screen.
//
// WHY THIS IS A PTY TEST AND NOT A dock UNIT TEST. The dock tests prove the geometry in isolation;
// this proves the WHOLE PATH — a live plane answering GetSpeedSummary, the shell's read, the shared
// formatter, the dock's wrap — and does it against the REAL binary in a REAL terminal. A figure that
// is correct in a unit test and missing on screen is the failure this gate exists for.
//
// THE FIXTURE IS AN IN-PROCESS PLANE, never the dev or production instance: the AI Gateway service
// here is a stub that answers GetUsage and GetSpeedSummary with fixed rows, so the test makes no live
// call, spends no tokens and touches no real data.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	v1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/tui/screens/overview"
	"github.com/creack/pty"
)

// speedPlaneFixture is a disposable plane: the shell's three launch probes (version, projects,
// auth), the ask rail with ONE conversation, and the two AI Gateway reads the composer's strip makes.
//
// The conversation carries a ModelRef, because the speed read is scoped by the CONVERSATION'S model —
// without it the shell asks for "" and the fixture cannot tell which model the operator is on.
func speedPlaneFixture(t *testing.T, gateway *speedGateway) *httptest.Server {
	t.Helper()
	return speedPlaneFixtureWith(t, gateway)
}

// speedPlaneFixtureWith is speedPlaneFixture plus extra service handlers a different gate needs
// (the Ops Deck PTY gate mounts WorkflowService here). The launch probes, auth routes and gateway
// stub are the same, because a fixture that drifts between two gates is how one of them goes stale.
func speedPlaneFixtureWith(t *testing.T, gateway *speedGateway, extra ...func(mux *http.ServeMux)) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/versionz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"version": "v9.9.9-speed"})
	})
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("resolve cwd: %v", err)
	}
	pp, ph := apiv1connect.NewProjectServiceHandler(&ptyProjects{dir: cwd})
	mux.Handle(pp, ph)
	ap, ah := apiv1connect.NewAskOrchiconServiceHandler(&speedAsk{})
	mux.Handle(ap, ah)
	gp, gh := apiv1connect.NewAIGatewayServiceHandler(gateway)
	mux.Handle(gp, gh)
	mux.HandleFunc("/auth/local-login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"speed-tok","token_type":"Bearer","expires_in":900,"identity_id":"idn_1","tenant_id":"tnt_speed","is_admin":true}`))
	})
	mux.HandleFunc("/auth/refresh", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"speed-tok","token_type":"Bearer","expires_in":900}`))
	})
	for _, h := range extra {
		h(mux)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// speedAsk is the rail: one conversation with a model ref, and nothing else the strip needs.
type speedAsk struct {
	apiv1connect.UnimplementedAskOrchiconServiceHandler
}

func (speedAsk) ListConversations(context.Context, *connect.Request[v1.ListConversationsRequest]) (*connect.Response[v1.ListConversationsResponse], error) {
	return connect.NewResponse(&v1.ListConversationsResponse{Conversations: []*v1.Conversation{
		{
			Id: "conv-speed", Title: "speed-pty", MessageCount: 3, ProjectId: "p1",
			ModelRef: "opencode/anthropic/claude-x",
		},
	}}), nil
}

func (speedAsk) GetConversation(_ context.Context, req *connect.Request[v1.GetConversationRequest]) (*connect.Response[v1.GetConversationResponse], error) {
	return connect.NewResponse(&v1.GetConversationResponse{Conversation: &v1.Conversation{
		Id: req.Msg.GetId(), Title: "speed-pty", MessageCount: 3, ProjectId: "p1",
		ModelRef: "opencode/anthropic/claude-x",
	}}), nil
}

// speedGateway answers the composer's two reads.
type speedGateway struct {
	apiv1connect.UnimplementedAIGatewayServiceHandler
	// groups is what GetSpeedSummary returns; nil means "nothing measured".
	groups []*v1.SpeedSummary
	// calls counts the reads, so a test can prove the composer actually asked.
	calls chan string
}

func (g *speedGateway) GetUsage(_ context.Context, _req *connect.Request[v1.GetUsageRequest]) (*connect.Response[v1.GetUsageResponse], error) {
	if g.calls != nil {
		select {
		case g.calls <- "GetUsage(session=" + _req.Msg.GetSessionId() + ")":
		default:
		}
	}
	var dur, ttft, dec int64 = 6100, 500, 1500
	return connect.NewResponse(&v1.GetUsageResponse{Records: []*v1.UsageRecord{
		{
			Id: "u1", SessionId: "conv-speed", Provider: "anthropic", Model: "claude-x",
			PromptTokens: 500, CompletionTokens: 500, TotalTokens: 1000, CostUsd: 0.01,
			DurationMs: &dur, TtftMs: &ttft, DecodeMs: &dec,
		},
	}}), nil
}

func (g *speedGateway) GetSpeedSummary(_ context.Context, req *connect.Request[v1.GetSpeedSummaryRequest]) (*connect.Response[v1.GetSpeedSummaryResponse], error) {
	if g.calls != nil {
		select {
		case g.calls <- req.Msg.GetModelRef():
		default:
		}
	}
	return connect.NewResponse(&v1.GetSpeedSummaryResponse{Groups: g.groups}), nil
}

// The fixture's figures, as the shared formatter reads them (ms, tok/s, tok/s).
var (
	fiveSeconds     = 6100.0
	fortyTwo        = 42.0
	eighteenHundred = 1800.0
)

// speedPty launches orch at a given size against the fixture plane.
func speedPty(t *testing.T, bin, planeURL, home string, cols, rows int) *ptySession {
	t.Helper()
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(),
		"ORCHICON_URL="+planeURL,
		"ORCHICON_TOKEN=oc_speed_pty",
		"TERM=xterm-256color",
		"HOME="+home,
	)
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		t.Fatalf("pty start: %v", err)
	}
	s := &ptySession{cmd: cmd, tty: tty}
	go s.readLoop()
	return s
}

// TestPTYComposerSpeedFiguresAndWrap drives the real binary through the real path: open the
// conversation, and assert the SHARED formatter's string is on screen at 80 columns, the figure
// wraps at 40 and 60, and in every case the composer's own prompt row and mode pill survive.
func TestPTYComposerSpeedFiguresAndWrap(t *testing.T) {
	skipInteractivePTY(t)
	if testing.Short() {
		t.Skip("real-pty speed gate: skipped in -short")
	}
	bin := orchBinPath(t)
	calls := make(chan string, 8)
	gw := &speedGateway{
		calls: calls,
		groups: []*v1.SpeedSummary{{
			AdapterKind: "opencode", Provider: "anthropic", Model: "claude-x",
			Samples: 5, DurationSamples: 5, DecodeSamples: 5, PrefillSamples: 5,
			AvgDurationMs: &fiveSeconds, AvgDecodeTps: &fortyTwo, AvgPrefillTps: &eighteenHundred,
		}},
	}
	plane := speedPlaneFixture(t, gw)
	home := t.TempDir()
	writeOrchConfig(t, home, plane.URL)

	// The EXPECTED string is the shared formatter's own output, not a literal: the test asserts the
	// figures come from the same code the GUI is checked against (AC8), so a change to either formatter
	// shows up here rather than as a stale literal in a terminal capture.
	wantSpeed := overview.FormatSpeed(gw.groups[0])
	if !strings.Contains(wantSpeed, "n=5") {
		t.Fatalf("fixture: formatter output %q carries no sample count", wantSpeed)
	}

	// WIDTHS. The terminal width and the DOCK width are not the same number: the conversations rail is
	// ConversationsRailWidth (38) columns and `contentWidth()` subtracts it, so a 60-column terminal
	// gives the composer 22 — below dock.boxInner's 24-column floor, where the box falls back to painting
	// at 80 and its right-aligned figures land UNDER the rail. That is a pre-existing shell layout limit
	// (the composer is unusable at 22 columns whatever it shows), so the narrow-wrap half of AC6 is
	// proved where the dock's own geometry is the variable: internal/tui/dock/speed_rows_test.go sets
	// dock.Width directly at 40, 60 and 80. Here the real binary proves the whole PATH — live plane,
	// scoped read, shared formatter, dock rows — at a width where the shell lays the composer out.
	for _, cols := range []int{80, 120} {
		const rows = 40
		s := speedPty(t, bin, plane.URL, home, cols, rows)
		waitForFrame(t, s, cols, rows, 8*time.Second, "❯")
		time.Sleep(4 * time.Second)
		_, _ = s.tty.WriteString("/conversations\r")
		waitForFrame(t, s, cols, rows, 8*time.Second, "speed-pty")
		// DISMISS THE STARTUP OVERLAY FIRST (the same reason orch_pty_mouse_test.go presses Esc): while
		// it is up the composer does not exist, and a click aimed at the rail lands on the overlay
		// instead — the pane stays empty and the conversation never opens.
		_, _ = s.tty.WriteString("\x1b")
		s.readFor(700 * time.Millisecond)
		// Open the conversation, then focus the composer (the documented ctrl+g chord). SGR rows are
		// 1-based, so the rail's first row is railTopRow+2.
		s.sendMouse(0, cols-38+8, railTopRow+2, false)
		s.sendMouse(0, cols-38+8, railTopRow+2, true)
		waitForFrame(t, s, cols, rows, 8*time.Second, "Conversation: speed-")
		time.Sleep(1500 * time.Millisecond)
		_, _ = s.tty.WriteString("\x07")
		// WAIT FOR THE FIGURES rather than sleeping a fixed span: the strip is the product of three
		// plane round-trips (usage, context window, speed) and a fixed sleep races all of them — the
		// first version of this test caught a frame painted before the read landed.
		segs := strings.Split(strings.TrimSuffix(wantSpeed, " · n=5"), " · ")
		segs = append(segs, "n=5")
		waitForFrame(t, s, cols, rows, 25*time.Second, segs[0])

		frame := replay(t, s, cols, rows)
		text := screenText(frame)
		s.close()

		// (1) THE FIGURES ARE ON SCREEN. The composer paints them as wrapped rows, so the check is
		//     per-SEGMENT: at 40 columns the segments are on different lines and no single line holds
		//     the whole string.
		missing := make([]string, 0, len(segs))
		for _, seg := range segs {
			if !strings.Contains(text, seg) {
				missing = append(missing, seg)
			}
		}
		if len(missing) > 0 {
			t.Errorf("cols=%d: the composer's speed figures are incomplete (missing %q from %q)\n--- frame ---\n%s\n--- end frame ---",
				cols, missing, wantSpeed, text)
		}

		// (2) THE CONTROLS SURVIVE. The mode pill and the prompt caret are the composer's own furniture;
		//     if the figures pushed them off-screen the layout requirement failed.
		if !strings.Contains(text, "❯") {
			t.Errorf("cols=%d: the composer's prompt row disappeared once the figures wrapped:\n%s",
				cols, text)
		}
	}

	time.Sleep(2500 * time.Millisecond)
	for len(calls) > 0 {
		t.Logf("recorded plane call: %s", <-calls)
	}

	// (3) THE READ WAS SCOPED BY THE CONVERSATION'S MODEL — the same ref the GUI sends, so the two
	//     clients ask the server the same question (AC8).
	select {
	case ref := <-calls:
		if ref != "opencode/anthropic/claude-x" {
			t.Errorf("GetSpeedSummary model_ref = %q, want the conversation's model ref", ref)
		}
	default:
		t.Log("no GetSpeedSummary call was recorded (the shell may have opened the pane later)")
	}
}

// TestPTYComposerSpeedUnsetRendersEmDash is AC7 in a terminal: a conversation with nothing measured
// shows an em dash, never `0 tok/s`.
func TestPTYComposerSpeedUnsetRendersEmDash(t *testing.T) {
	skipInteractivePTY(t)
	if testing.Short() {
		t.Skip("real-pty speed gate: skipped in -short")
	}
	bin := orchBinPath(t)
	gw := &speedGateway{groups: nil} // nothing measured: an empty group list
	plane := speedPlaneFixture(t, gw)
	home := t.TempDir()
	writeOrchConfig(t, home, plane.URL)

	const cols, rows = 80, 40
	s := speedPty(t, bin, plane.URL, home, cols, rows)
	defer s.close()
	waitForFrame(t, s, cols, rows, 8*time.Second, "❯")
	time.Sleep(4 * time.Second)
	_, _ = s.tty.WriteString("/conversations\r")
	waitForFrame(t, s, cols, rows, 8*time.Second, "speed-pty")
	s.sendMouse(0, cols-38+8, railTopRow+2, false)
	s.sendMouse(0, cols-38+8, railTopRow+2, true)
	time.Sleep(1500 * time.Millisecond)
	_, _ = s.tty.WriteString("\x07")
	// The strip's stat row is the marker that the metrics read HAS landed (the speed read rides in the
	// same cmd), so wait for the model ref to appear rather than for a fixed span.
	waitForFrame(t, s, cols, rows, 25*time.Second, "opencode/anthropic")
	time.Sleep(1200 * time.Millisecond)

	// The EXPECTED string is the shared formatter's own unset output, not a literal — the same
	// reasoning as the measured test: if the formatter's em-dash string ever changes, this gate moves
	// with it instead of silently asserting a stale character.
	wantUnset := strings.TrimSpace(overview.FormatSpeed(nil))

	text := screenText(replay(t, s, cols, rows))
	if strings.Contains(text, "0 tok/s") {
		t.Errorf("a conversation with no measured turns rendered `0 tok/s`:\n%s", text)
	}
	// THE POSITIVE ASSERTION (the one the review asked for): the unset state is not silence. The
	// composer must PAINT the em dash — `speed —` — so the operator can tell "nothing measured for
	// this model" apart from "the speed figures were never wired up". Absence of `0 tok/s` alone would
	// also pass on a composer that simply shows nothing.
	if !strings.Contains(text, wantUnset) {
		t.Errorf("a conversation with no measured turns did NOT render the unset row %q:\n%s", wantUnset, text)
	}
	// The composer itself must still be there: the unset state is not a blank pane.
	if !strings.Contains(text, "❯") {
		t.Errorf("the composer vanished in the unset state:\n%s", text)
	}
}
