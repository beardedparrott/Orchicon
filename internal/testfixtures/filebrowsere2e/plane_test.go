package filebrowsere2e

// plane_test.go — the FIXTURE PLANE's own contract, pinned without the live gate.
//
// WHY THIS FILE EXISTS. The GUI leg (scripts/e2e/designer-integration-gui.py) drives the SPA
// against this plane, and every Designer observation it makes is only as good as the bytes the
// plane put on the wire. If the scripted write turn silently stops emitting a tool call, or the
// artifact route starts serving something outside the artifact root, the browser leg either fails
// confusingly or — worse — passes while proving nothing. These tests hold both halves still.
//
// WHAT IS *NOT* PINNED HERE. Tenant isolation and path containment of the REAL artifact handler
// belong to internal/askorchicon/artifact_http_test.go, which runs against Postgres. This fixture
// has no database and no tenant, so it pins only its own narrower rule.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
)

// askHandler adapts the fixture's Ask to the generated handler constructor, which returns the wire
// path alongside the handler. The path is discarded: these tests reach the service through the
// generated CLIENT, not through a hand-built URL.
func askHandler(svc apiv1connect.AskOrchiconServiceHandler) http.Handler {
	_, h := apiv1connect.NewAskOrchiconServiceHandler(svc)
	return h
}

// askFixture builds a plane over an artifact root and returns a client bound to it. The server is
// torn down with the test.
func askFixture(t *testing.T, artifactRoot string) (apiv1connect.AskOrchiconServiceClient, *AskState) {
	t.Helper()
	state := &AskState{}
	srv := httptest.NewServer(askHandler(Ask{State: state, ArtifactRoot: artifactRoot}))
	t.Cleanup(srv.Close)
	return apiv1connect.NewAskOrchiconServiceClient(srv.Client(), srv.URL), state
}

// TestScriptedWriteTurnAppearsInTranscript pins the ONLY thing the Designer auto-open leg reads:
// after an operator sends the token, the transcript carries an assistant row AFTER the last user
// row, and that row has a write_file tool call naming the target.
func TestScriptedWriteTurnAppearsInTranscript(t *testing.T) {
	client, state := askFixture(t, t.TempDir())
	ctx := context.Background()

	before, err := client.ListMessages(ctx, connect.NewRequest(&v1.ListMessagesRequest{ConversationId: ConvID}))
	if err != nil {
		t.Fatalf("ListMessages before a scripted turn: %v", err)
	}
	if got := len(before.Msg.GetMessages()); got != MsgRows {
		t.Fatalf("filler transcript length = %d, want %d — a scripted row leaked in early", got, MsgRows)
	}

	if err := runTurn(ctx, client, WriteMDToken+" project"); err != nil {
		t.Fatalf("ChatStream(project): %v", err)
	}

	after, err := client.ListMessages(ctx, connect.NewRequest(&v1.ListMessagesRequest{ConversationId: ConvID}))
	if err != nil {
		t.Fatalf("ListMessages after a scripted turn: %v", err)
	}
	wire := after.Msg.GetMessages()
	if got, want := len(wire), MsgRows+2; got != want {
		t.Fatalf("transcript length after one scripted turn = %d, want %d", got, want)
	}

	// THE WIRE IS NEWEST-FIRST, EXACTLY AS THE REAL SERVER SERVES IT
	// (internal/db.ListMessages: `ORDER BY created_at DESC`), so this test reads the transcript the
	// same way the SPA does: useListMessages `.reverse()`s the page
	// (frontend/src/api/askOrchicon.ts:386) before any consumer sees it.
	//
	// An earlier revision of this fixture served chronological rows and this test asserted on them
	// directly, which pinned the WRONG contract. The SPA's own reversal then handed extractTurnDesignerCandidate
	// a backwards transcript, the backward scan for "the last user message" ran off the end, and the
	// scripted tool call — present and correct on the wire — never opened the Designer.
	msgs := make([]*v1.ChatMessage, len(wire))
	for i, m := range wire {
		msgs[len(wire)-1-i] = m
	}
	// The newest row on the wire must be the scripted assistant row: that is what makes the turn
	// current for the client.
	if got := wire[0].GetId(); got != "m-wr-1-a" {
		t.Errorf("newest wire row = %q, want %q — the fixture must serve newest-first like the real server",
			got, "m-wr-1-a")
	}

	// extractTurnDesignerCandidate scans only what follows the LAST user message, so the scripted
	// pair must sit after every filler user row or the hook never runs and the leg is unprovable.
	lastUser := -1
	for i, m := range msgs {
		if m.GetRole() == "user" {
			lastUser = i
		}
	}
	if lastUser != MsgRows {
		t.Fatalf("last user row index = %d, want %d — a scripted pair must follow the filler", lastUser, MsgRows)
	}

	var found *v1.ToolCall
	for _, m := range msgs[lastUser+1:] {
		if m.GetRole() != "assistant" {
			continue
		}
		for _, tc := range m.GetToolCalls() {
			found = tc
		}
	}
	if found == nil {
		t.Fatal("no tool call in the scripted turn's tail — extractTurnDesignerCandidate would see nothing")
	}
	if got := found.GetFunctionName(); got != "write_file" {
		t.Errorf("tool call function = %q, want write_file", got)
	}
	var args map[string]string
	if err := json.Unmarshal([]byte(found.GetArguments()), &args); err != nil {
		t.Fatalf("tool call arguments are not JSON (%q): %v", found.GetArguments(), err)
	}
	if got, want := args["path"], WrittenProjectMDPath; got != want {
		t.Errorf("written path = %q, want the project-relative %q", got, want)
	}
	if strings.HasPrefix(args["path"], "/") {
		t.Errorf("project target produced an ABSOLUTE path %q — the client would read it as an artifact", args["path"])
	}

	if turns := state.turns(); len(turns) != 1 || turns[0] != writeTargetProject {
		t.Errorf("state.turns() = %v, want [%s]", turns, writeTargetProject)
	}
}

// TestScriptedArtifactTurnIsAbsolute pins the OTHER leg: an `artifact` target emits an ABSOLUTE
// path under the artifact root, because that is precisely what makes the client treat the write as
// a conversation artifact instead of a project asset.
func TestScriptedArtifactTurnIsAbsolute(t *testing.T) {
	root := t.TempDir()
	client, _ := askFixture(t, root)
	ctx := context.Background()

	if err := runTurn(ctx, client, WriteMDToken+" artifact"); err != nil {
		t.Fatalf("ChatStream(artifact): %v", err)
	}
	resp, err := client.ListMessages(ctx, connect.NewRequest(&v1.ListMessagesRequest{ConversationId: ConvID}))
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	var path string
	for _, m := range resp.Msg.GetMessages() {
		for _, tc := range m.GetToolCalls() {
			var args map[string]string
			if err := json.Unmarshal([]byte(tc.GetArguments()), &args); err != nil {
				t.Fatalf("tool call arguments are not JSON: %v", err)
			}
			path = args["path"]
		}
	}
	if path == "" {
		t.Fatal("no write_file tool call for an artifact target")
	}
	if !strings.HasPrefix(path, string(filepath.Separator)) {
		t.Fatalf("artifact path %q is not absolute — the client would treat it as a project asset", path)
	}
	if want := filepath.Join(root, ConvID, ArtifactPlanName); path != want {
		t.Errorf("artifact path = %q, want %q", path, want)
	}
}

// TestArtifactTargetWithoutRootEmitsNoToolCall pins the degradation: a plane with no artifact root
// must not advertise a write it cannot serve, or the browser leg would chase a 404.
func TestArtifactTargetWithoutRootEmitsNoToolCall(t *testing.T) {
	state := &AskState{}
	srv := httptest.NewServer(askHandler(Ask{State: state})) // ArtifactRoot empty
	t.Cleanup(srv.Close)
	client := apiv1connect.NewAskOrchiconServiceClient(srv.Client(), srv.URL)
	ctx := context.Background()

	if err := runTurn(ctx, client, WriteMDToken+" artifact"); err != nil {
		t.Fatalf("ChatStream(artifact): %v", err)
	}
	resp, err := client.ListMessages(ctx, connect.NewRequest(&v1.ListMessagesRequest{ConversationId: ConvID}))
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	for _, m := range resp.Msg.GetMessages() {
		if len(m.GetToolCalls()) != 0 {
			t.Errorf("plane with no artifact root advertised a tool call: %v", m.GetToolCalls())
		}
	}
}

// TestWriteTargetFor pins the token grammar: no token, a bare token, an unknown target and a
// mixed-case target must each resolve the way the plane claims they do.
func TestWriteTargetFor(t *testing.T) {
	cases := []struct {
		message string
		want    string
		ok      bool
	}{
		{"write me a plan", "", false},
		{WriteMDToken, "", false},
		{WriteMDToken + "   ", "", false},
		{WriteMDToken + " project", writeTargetProject, true},
		{"please " + WriteMDToken + " PROJECT please", writeTargetProject, true},
		{WriteMDToken + "artifact", writeTargetArtifact, true},
		{WriteMDToken + " sideways", "", false},
	}
	for _, tc := range cases {
		got, ok := writeTargetFor(tc.message)
		if got != tc.want || ok != tc.ok {
			t.Errorf("writeTargetFor(%q) = (%q,%v), want (%q,%v)", tc.message, got, ok, tc.want, tc.ok)
		}
	}
}

// TestArtifactRouteServesOnlyTheAllowlist pins the fixture's own refusals. The REAL containment
// rules are internal/askorchicon/artifact_http_test.go's job; this pins that the fixture does not
// widen them.
func TestArtifactRouteServesOnlyTheAllowlist(t *testing.T) {
	root := t.TempDir()
	conv := filepath.Join(root, ConvID)
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "FBE2E_ART_HIT\n"
	if err := os.WriteFile(filepath.Join(conv, ArtifactPlanName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(Mux(map[string]string{MainID: conv}, root))
	t.Cleanup(srv.Close)
	artifactURL := func(id, path string) string {
		return srv.URL + "/api/v1/ask/conversations/" + id + "/artifact?path=" + path
	}

	cases := []struct {
		name   string
		method string
		url    string
		want   int
	}{
		{"serves the allowlisted artifact", http.MethodGet, artifactURL(ConvID, conv+"/"+ArtifactPlanName), http.StatusOK},
		{"rejects a foreign conversation", http.MethodGet, artifactURL("c-other", conv+"/"+ArtifactPlanName), http.StatusNotFound},
		{"rejects a non-allowlisted basename", http.MethodGet, artifactURL(ConvID, conv+"/secret.txt"), http.StatusNotFound},
		{"rejects a traversal segment", http.MethodGet, artifactURL(ConvID, conv+"/../"+ConvID+"/"+ArtifactPlanName), http.StatusNotFound},
		{"rejects an empty path", http.MethodGet, srv.URL + "/api/v1/ask/conversations/" + ConvID + "/artifact", http.StatusNotFound},
		{"rejects a non-GET", http.MethodPost, artifactURL(ConvID, conv+"/"+ArtifactPlanName), http.StatusMethodNotAllowed},
	}
	for _, tc := range cases {
		req, err := http.NewRequest(tc.method, tc.url, nil)
		if err != nil {
			t.Fatalf("%s: build request: %v", tc.name, err)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.name, resp.StatusCode, tc.want)
		}
	}

	// No artifact root at all: the route must refuse everything, not serve from a zero value.
	noRoot := httptest.NewServer(Mux(map[string]string{MainID: conv}, ""))
	t.Cleanup(noRoot.Close)
	noRootReq, _ := http.NewRequest(http.MethodGet, noRoot.URL+"/api/v1/ask/conversations/"+ConvID+"/artifact?path="+conv+"/"+ArtifactPlanName, nil)
	noRootResp, err := noRoot.Client().Do(noRootReq)
	if err != nil {
		t.Fatalf("no-artifact-root plane: %v", err)
	}
	defer noRootResp.Body.Close()
	if noRootResp.StatusCode != http.StatusNotFound {
		t.Errorf("no-artifact-root plane: status = %d, want 404", noRootResp.StatusCode)
	}
}

// runTurn drains one ChatStream to completion, so a turn that never ends fails loudly here rather
// than hanging the browser leg.
func runTurn(ctx context.Context, client apiv1connect.AskOrchiconServiceClient, message string) error {
	stream, err := client.ChatStream(ctx, connect.NewRequest(&v1.ChatStreamRequest{
		ConversationId: ConvID,
		Message:        message,
	}))
	if err != nil {
		return err
	}
	defer stream.Close()
	// Receive() returns false at end-of-stream OR on error, so the error is read from Err().
	for stream.Receive() {
		if stream.Msg().GetDone() != nil {
			return nil
		}
	}
	if err := stream.Err(); err != nil {
		return err
	}
	return nil
}

// TestTurnStartedAnnouncesTheServedAssistantID pins the contract whose violation silently killed
// the Designer auto-open leg (live diagnosis, run 01M995BBK94FWRRR6M28EQ1NV1).
//
// ChatStream announces a pending assistant message id in TurnStarted, and the SPA finalizes the
// turn in an effect that waits for a durable transcript row with exactly that id
// (frontend/src/routes/ask-orchicon.tsx: `messages.find((m) => m.id === pendingReplyId)`). When the
// plane announced "m-echo" while ListMessages served "m-wr-1-a", that lookup never resolved: the
// turn stayed "thinking" forever, was never observed idle, and useDesignerAutoOpen — which scans
// only while idle — never ran. The plane recorded the tool call perfectly and the Designer still
// never opened. Nothing about that failure is visible in the transcript bytes, which is why it
// needs its own assertion: the two ids must be the same id.
func TestTurnStartedAnnouncesTheServedAssistantID(t *testing.T) {
	client, _ := askFixture(t, t.TempDir())
	ctx := context.Background()

	stream, err := client.ChatStream(ctx, connect.NewRequest(&v1.ChatStreamRequest{
		ConversationId: ConvID,
		Message:        WriteMDToken + " project",
	}))
	if err != nil {
		t.Fatalf("ChatStream(scripted turn): %v", err)
	}
	defer stream.Close()

	var announced string
	for stream.Receive() {
		if started := stream.Msg().GetTurnStarted(); started != nil {
			announced = started.GetAssistantMessageId()
		}
	}
	if err := stream.Err(); err != nil {
		t.Fatalf("ChatStream(scripted turn) drain: %v", err)
	}
	if announced == "" {
		t.Fatal("TurnStarted carried no AssistantMessageId — the client can never finalize the turn")
	}

	// The id announced on the stream MUST be served by ListMessages, or the turn never settles.
	msgs, err := client.ListMessages(ctx, connect.NewRequest(&v1.ListMessagesRequest{ConversationId: ConvID}))
	if err != nil {
		t.Fatalf("ListMessages after a scripted turn: %v", err)
	}
	for _, m := range msgs.Msg.GetMessages() {
		if m.GetId() != announced {
			continue
		}
		if got := m.GetRole(); got != "assistant" {
			t.Errorf("TurnStarted id %q resolves to a %q row, want assistant", announced, got)
		}
		if len(m.GetToolCalls()) == 0 {
			t.Errorf("TurnStarted id %q resolves to the assistant row with NO tool call — "+
				"the auto-open hook would find nothing to open", announced)
		}
		return
	}
	t.Errorf("TurnStarted announced id %q but ListMessages never serves it "+
		"(served: %d rows, none with that id) — the SPA would wait forever to finalize the turn",
		announced, len(msgs.Msg.GetMessages()))
}

// TestRecordReturnsTheAssistantRowItServes pins record() against ListMessages directly, so the
// derivation cannot drift from the id ListMessages computes.
func TestRecordReturnsTheAssistantRowItServes(t *testing.T) {
	state := &AskState{}
	first := state.record("project")
	second := state.record("artifact")
	if first == "" || second == "" {
		t.Fatalf("record() returned empty ids (%q, %q)", first, second)
	}
	if first == second {
		t.Fatalf("record() returned the same id twice (%q) — turns are not addressable", first)
	}

	srv := httptest.NewServer(askHandler(Ask{State: state}))
	t.Cleanup(srv.Close)
	client := apiv1connect.NewAskOrchiconServiceClient(srv.Client(), srv.URL)

	resp, err := client.ListMessages(context.Background(), connect.NewRequest(
		&v1.ListMessagesRequest{ConversationId: ConvID}))
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	served := map[string]bool{}
	for _, m := range resp.Msg.GetMessages() {
		served[m.GetId()] = true
	}
	for _, want := range []string{first, second} {
		if !served[want] {
			t.Errorf("record() returned %q but ListMessages never serves that id", want)
		}
	}
}

// TestNilStateRecordIsHarmless keeps the zero-value Ask (the pre-token fixture) legal: a nil State
// must not panic, and ChatStream must still fall back to an announce id.
func TestNilStateRecordIsHarmless(t *testing.T) {
	var state *AskState
	if got := state.record("project"); got != "" {
		t.Errorf("nil AskState.record() = %q, want \"\"", got)
	}
}
