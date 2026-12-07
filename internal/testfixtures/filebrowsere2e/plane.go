// Package filebrowsere2e is the SHARED disposable plane for the file-browser end-to-end
// capstone's GUI leg (work item end-to-end-proof-file-browser-through-both-real-surfaces-gui-tui).
//
// WHY THIS EXISTS. The GUI half of the proof needs a REAL HTTP plane the SPA can talk to over
// Connect — no mocked RPCs. The dev instance (:8080) cannot serve this: its credential is not
// available to this run, and pointing the SPA at a shared plane would make every observation a
// statement about whatever projects happen to live there. So the browser talks to a plane that
// binds its own port (18081) and is built from THIS tree's source, exactly as
// internal/testfixtures/activitye2e does for the activity-line capstone.
//
// IT SERVES THE REAL CONTAINMENT CODE. ListProjectFiles and ReadProjectFile delegate to
// internal/project.ListFilesInDir / ReadFileInDir — the same functions the shipped server calls —
// so the refusal the browser sees for `../` traversal and for an outside-pointing symlink is
// produced by the production path, not by a stub that could disagree with it.
//
// WHAT IS *NOT* REAL, AND WHY THAT IS HONEST. Services the file browser does not exercise (audit
// events, provider catalogs, work-item lists, …) answer with a ZERO message via the catch-all in
// Mux, because the shell polls them on boot and a 404 would blank the page. That is a fixture
// answering "empty tenant", not a mock of the RPC under test: every assertion in the spec is about
// ListProjectFiles / ReadProjectFile, and those two run the production code over real files on
// disk. Every response carries X-Plane: fbe2e so the spec can PROVE a given response came from
// here and not from a Playwright route stub.
package filebrowsere2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/project"
)

// PlaneHeader marks every response as coming from this fixture plane. The Playwright spec asserts
// its presence on each RPC response, which is what turns "no mocked RPCs" from a claim into a
// check: a Playwright route stub cannot set it.
const PlaneHeader = "X-Plane"

// PlaneHeaderValue is the value the spec looks for.
const PlaneHeaderValue = "fbe2e"

const (
	// MainID is the project with a fully populated fixture directory (the one both clients browse).
	MainID = "p-main"
	// NoDirID is the project whose project_dir is NOT set — ListProjectFiles/ReadProjectFile must
	// answer CodeFailedPrecondition for it.
	NoDirID = "p-nodir"
	// BrokenID is the project whose project_dir points at a directory that no longer exists.
	BrokenID = "p-broken"

	// ConvID is the one conversation the Ask page opens.
	ConvID = "c-fbe2e"
	// ConvTitle is its rail label.
	ConvTitle = "fbe2e-conversation"
	// MsgRows is how many transcript rows it serves — enough that the transcript scrolls beneath
	// an open file rail, which is what the scroll-parity assertions need.
	MsgRows = 60
)

// Projects answers the project list and serves the two file RPCs from the REAL containment code.
type Projects struct {
	apiv1connect.UnimplementedProjectServiceHandler
	// Dirs maps project id -> project_dir. A missing/empty value is a project with no project_dir.
	Dirs map[string]string
}

func (p *Projects) projectName(id string) string {
	switch id {
	case MainID:
		return "fbe2e-main"
	case NoDirID:
		return "fbe2e-nodir"
	case BrokenID:
		return "fbe2e-broken"
	}
	return id
}

func (p *Projects) ListProjects(context.Context, *connect.Request[v1.ListProjectsRequest]) (*connect.Response[v1.ListProjectsResponse], error) {
	out := &v1.ListProjectsResponse{}
	// Deterministic order: the SPA's project selector is driven by index in places, and map
	// iteration order would make "select the same project" flaky.
	for _, id := range []string{MainID, NoDirID, BrokenID} {
		out.Projects = append(out.Projects, &v1.Project{
			Id:         id,
			Name:       p.projectName(id),
			ProjectDir: p.Dirs[id],
		})
	}
	return connect.NewResponse(out), nil
}

func (p *Projects) GetProject(_ context.Context, req *connect.Request[v1.GetProjectRequest]) (*connect.Response[v1.GetProjectResponse], error) {
	id := req.Msg.GetId()
	return connect.NewResponse(&v1.GetProjectResponse{Project: &v1.Project{
		Id:         id,
		Name:       p.projectName(id),
		ProjectDir: p.Dirs[id],
	}}), nil
}

// ListProjectFiles delegates to the production containment code.
func (p *Projects) ListProjectFiles(_ context.Context, req *connect.Request[v1.ListProjectFilesRequest]) (*connect.Response[v1.ListProjectFilesResponse], error) {
	resp, err := project.ListFilesInDir(p.Dirs[req.Msg.GetId()], req.Msg.GetSubpath())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// ReadProjectFile delegates to the production containment code, so traversal and symlink escapes
// are refused exactly as the shipped server refuses them.
func (p *Projects) ReadProjectFile(_ context.Context, req *connect.Request[v1.ReadProjectFileRequest]) (*connect.Response[v1.ReadProjectFileResponse], error) {
	resp, err := project.ReadFileInDir(p.Dirs[req.Msg.GetId()], req.Msg.GetPath())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(resp), nil
}

// WriteMDToken is the operator message that makes a turn a SCRIPTED markdown write.
//
// WHY A TOKEN AND NOT A MODEL. The Designer's auto-open of a written `.md` is driven by the
// transcript, and fabricating a model reply would be a claim about a model that never ran here.
// The token makes the turn explicit: the operator types it, the plane records that the turn wrote
// a file, and ListMessages then reports the tool call the real auto-open code looks for.
//
// WHAT FOLLOWS THE TOKEN selects the target: `project` writes a project-relative `.md`,
// `artifact` writes one OUTSIDE the project tree (a conversation artifact). Two turns are needed
// to prove both, because a single turn's project path outranks its artifact path in the hook.
const WriteMDToken = "FBE2E_WRITE_MD"

// Write targets, the words that follow WriteMDToken in the operator message.
const (
	writeTargetProject  = "project"
	writeTargetArtifact = "artifact"
)

// AskState is the ONLY conversation state this fixture keeps, and it is deliberately tiny: the
// list of scripted write targets, in order. Everything else about the transcript is derived.
type AskState struct {
	mu      sync.Mutex
	targets []string
}

// record appends one scripted turn's target and returns the id of the ASSISTANT row ListMessages
// will serve for it, so ChatStream can announce the SAME id in TurnStarted.
//
// WHY THE ID HAS TO MATCH. The client finalizes a streaming turn in an effect that waits for a
// durable row whose id equals the pendingReplyId it got from TurnStarted
// (frontend/src/routes/ask-orchicon.tsx, `messages.find((m) => m.id === pendingReplyId)`). If
// TurnStarted announces "m-echo" while ListMessages serves "m-wr-1-a", that find never resolves,
// isStreaming never clears, the turn is never observed idle, and useDesignerAutoOpen — which scans
// only while idle — never runs. The Designer therefore never opens even though the plane recorded
// the tool call perfectly. Announcing the served id is what lets the turn settle.
func (s *AskState) record(target string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.targets = append(s.targets, target)
	// The assistant row id is derived from the turn's position, exactly as ListMessages computes it.
	return "m-wr-" + strconv.Itoa(len(s.targets)) + "-a"
}

// turns snapshots the recorded targets.
func (s *AskState) turns() []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.targets...)
}

// Ask serves the one conversation the Ask page renders.
type Ask struct {
	apiv1connect.UnimplementedAskOrchiconServiceHandler
	// State carries the scripted write turns. Nil is legal and means "no scripted turn"
	// (a zero-message Ask behaves exactly as it did before this fixture grew the token).
	State *AskState
	// ArtifactRoot is the directory the conversation artifact route serves from. Empty means
	// the route answers 404 and a scripted `artifact` turn emits no tool call.
	ArtifactRoot string
}

func (Ask) ListConversations(context.Context, *connect.Request[v1.ListConversationsRequest]) (*connect.Response[v1.ListConversationsResponse], error) {
	return connect.NewResponse(&v1.ListConversationsResponse{Conversations: []*v1.Conversation{
		{Id: ConvID, Title: ConvTitle, MessageCount: MsgRows, ProjectId: MainID},
	}}), nil
}

func (Ask) GetConversation(_ context.Context, req *connect.Request[v1.GetConversationRequest]) (*connect.Response[v1.GetConversationResponse], error) {
	return connect.NewResponse(&v1.GetConversationResponse{Conversation: &v1.Conversation{
		Id: req.Msg.GetId(), Title: ConvTitle, MessageCount: MsgRows, ProjectId: MainID,
	}}), nil
}

// ListMessages returns the filler transcript plus one user+assistant row pair per SCRIPTED write
// turn, the assistant rows carrying the `write_file` tool calls the Designer's auto-open hook
// scans for.
//
// WHY THE ROWS ARE APPENDED AT THE END. extractTurnDesignerCandidate scans only what follows the
// LAST user message, so a scripted pair must sit after all the filler or the scan never sees it.
// The filler alternates user/assistant and ends on an assistant row, which keeps the parity of
// the appended pairs intact.
func (a Ask) ListMessages(_ context.Context, req *connect.Request[v1.ListMessagesRequest]) (*connect.Response[v1.ListMessagesResponse], error) {
	msgs := make([]*v1.ChatMessage, 0, MsgRows+2*len(a.State.turns()))
	for i := 1; i <= MsgRows; i++ {
		role := "user"
		if i%2 == 0 {
			role = "assistant"
		}
		msgs = append(msgs, &v1.ChatMessage{
			Id:             msgID(i),
			ConversationId: req.Msg.GetConversationId(),
			Role:           role,
			Content:        msgText(i),
		})
	}
	for n, target := range a.State.turns() {
		convID := req.Msg.GetConversationId()
		msgs = append(msgs,
			&v1.ChatMessage{
				Id:             "m-wr-" + strconv.Itoa(n+1) + "-u",
				ConversationId: convID,
				Role:           "user",
				Content:        WriteMDToken + " " + target,
			},
			&v1.ChatMessage{
				Id:             "m-wr-" + strconv.Itoa(n+1) + "-a",
				ConversationId: convID,
				Role:           "assistant",
				Content:        "wrote " + target + " markdown",
				ToolCalls:      a.writeToolCalls(target, "tc-wr-"+strconv.Itoa(n+1)),
			},
		)
	}
	// THE WIRE ORDER IS NEWEST-FIRST, AND THE FIXTURE HAS TO AGREE WITH THE REAL SERVER.
	//
	// internal/db.ListMessages serves `ORDER BY created_at DESC` (internal/db/ask_orchicon.go:474),
	// and the SPA's useListMessages then `.reverse()`s the page into chronological order
	// (frontend/src/api/askOrchicon.ts:386). Serving chronological rows from a fixture therefore
	// made the client hold the transcript BACKWARDS — the array ended on the OLDEST row (measured
	// live: 62 rows, lastId "m001", the first filler row). extractTurnDesignerCandidate scans
	// BACKWARD from the end for the last user message to decide where the current turn starts, so
	// it started at that oldest row, ran straight off the end of the array, and scanned nothing:
	// the tool call was on the wire, correctly recorded, and still never opened the Designer.
	//
	// Reversing here puts the scripted pair at the FRONT of the wire list, which is where the
	// newest rows are, and restores the chronological order every transcript consumer expects.
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return connect.NewResponse(&v1.ListMessagesResponse{Messages: msgs}), nil
}

// writeToolCalls is the `write_file` call a scripted turn reports for its target.
//
// THE PATH SHAPE IS THE WHOLE POINT. A project-relative path is a project asset; an ABSOLUTE path
// outside project_dir is a conversation artifact — the client splits the two on exactly that
// (toProjectRelative leaves an out-of-project absolute path absolute). An empty ArtifactRoot means
// the artifact target has nothing to point at, so no tool call is emitted rather than a broken one.
func (a Ask) writeToolCalls(target, id string) []*v1.ToolCall {
	var path string
	switch target {
	case writeTargetProject:
		path = WrittenProjectMDPath
	case writeTargetArtifact:
		if a.ArtifactRoot == "" {
			return nil
		}
		path = filepath.Join(a.ArtifactRoot, ConvID, ArtifactPlanName)
	default:
		return nil
	}
	args, err := json.Marshal(map[string]string{"path": path})
	if err != nil {
		return nil
	}
	return []*v1.ToolCall{{
		Id:           id,
		Type:         "function",
		FunctionName: "write_file",
		Arguments:    string(args),
	}}
}

// ChatStream streams ONE scripted turn: the ack, an echo of the operator's message, Done.
//
// WHY IT EXISTS. The Designer's "Note" button sends its note through the conversation composer,
// and the reviewer's blocker was that the popover was rendered off-screen — so the browser proof
// has to show the note actually REACHING the conversation, not merely that the box opened.
// Without this handler the send 404s (the catch-all below answers zero messages) and the SPA
// correctly reports a failure — which is right behaviour, but proves nothing about the note.
//
// IT ECHOES RATHER THAN REASONS, ON PURPOSE. This fixture answers "empty tenant"; a fabricated
// model reply would be a claim about a model that never ran here.
const echoPrefix = "note received: "

func (a Ask) ChatStream(
	_ context.Context,
	req *connect.Request[v1.ChatStreamRequest],
	st *connect.ServerStream[v1.ChatStreamResponse],
) error {
	// A scripted write turn is recorded BEFORE the stream opens, so the transcript the client
	// refetches when the turn ends already carries the tool call the auto-open hook scans.
	assistantID := ""
	if target, ok := writeTargetFor(req.Msg.GetMessage()); ok {
		assistantID = a.State.record(target)
	}
	if assistantID == "" {
		// No scripted write: the fixture has nothing durable to mirror this reply, so the client
		// is told a turn it can never finalize. That is the pre-existing behaviour and only the
		// non-scripted turns reach it; a scripted turn ALWAYS announces an id ListMessages serves.
		assistantID = "m-echo"
	}
	if err := st.Send(&v1.ChatStreamResponse{Event: &v1.ChatStreamResponse_TurnStarted{
		TurnStarted: &v1.TurnStarted{AssistantMessageId: assistantID},
	}}); err != nil {
		return err
	}
	// The stream must SPEND TIME, not complete in one flush.
	//
	// useDesignerAutoOpen scans the transcript on the FALSE edge of turnInFlight — the render where
	// a streaming turn stops. A stream that sends all three events and returns before React paints
	// is never observed in-flight, so that edge never fires and a perfectly recorded tool call is
	// never scanned. Real turns take time; so must this one.
	if err := st.Send(&v1.ChatStreamResponse{Event: &v1.ChatStreamResponse_TextChunk{
		TextChunk: &v1.TextChunk{Content: echoPrefix + req.Msg.GetMessage()},
	}}); err != nil {
		return err
	}
	// HOLD THE STREAM OPEN before the Done.
	//
	// Without this the three events flush in one go and the client never paints an
	// in-flight turn, so useDesignerAutoOpen's FALSE edge (the render where streaming
	// stops) never fires and a perfectly recorded tool call is never scanned.
	time.Sleep(1500 * time.Millisecond)
	// DONE, then the stream closes: the completion is what lets the client clear its
	// streaming line and hand the transcript its row back.
	return st.Send(&v1.ChatStreamResponse{Event: &v1.ChatStreamResponse_Done{Done: &v1.DoneSignal{}}})
}

// Identities answers the tenant resolution probes so the shell settles without a prompt.
//
// NOTE on the session: the SPA's own session is PLAIN HTTP (`/auth/session`, served in Mux below),
// not a Connect RPC. AuthService.GetIdentity is the Connect read the admin/settings surfaces use,
// so it is answered here with the same identity the /auth/session body reports.
type Identities struct {
	apiv1connect.UnimplementedAuthServiceHandler
}

func (Identities) GetIdentity(context.Context, *connect.Request[v1.GetIdentityRequest]) (*connect.Response[v1.GetIdentityResponse], error) {
	return connect.NewResponse(&v1.GetIdentityResponse{
		Identity: fixtureIdentity(),
	}), nil
}

func (Identities) ListIdentities(context.Context, *connect.Request[v1.ListIdentitiesRequest]) (*connect.Response[v1.ListIdentitiesResponse], error) {
	return connect.NewResponse(&v1.ListIdentitiesResponse{
		Identities: []*v1.Identity{fixtureIdentity()},
	}), nil
}

// fixtureIdentity is the one identity in this tenant: the tenant_id lives on the Identity message
// itself (there is no separate tenant_id field on the response).
func fixtureIdentity() *v1.Identity {
	return &v1.Identity{
		Id:           "id-fbe2e",
		TenantId:     "tnt-fbe2e",
		Username:     "fbe2e",
		DisplayName:  "fbe2e",
		Status:       "active",
		IdentityType: "user",
	}
}

// writeTargetFor reads the scripted write target out of an operator message.
//
// The token alone is not enough: `project` and `artifact` are different proofs, and a turn that
// says neither gets no tool call rather than a guessed one.
func writeTargetFor(message string) (string, bool) {
	idx := strings.Index(message, WriteMDToken)
	if idx < 0 {
		return "", false
	}
	rest := strings.TrimSpace(message[idx+len(WriteMDToken):])
	if rest == "" {
		return "", false
	}
	target := strings.ToLower(strings.Fields(rest)[0])
	switch target {
	case writeTargetProject, writeTargetArtifact:
		return target, true
	}
	return "", false
}

func msgID(i int) string { return "m" + pad(i) }

func msgText(i int) string { return "transcript row " + pad(i) }

func pad(i int) string {
	s := "00" + itoa(i)
	return s[len(s)-3:]
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

// Mux builds the whole fixture plane: the Connect services (path/handler pairs taken from the
// generated constructors, so the wire paths are the server's own), a zero-answer catch-all for the
// services the file browser does not exercise, the SPA's plain-HTTP auth routes, and the
// conversation artifact route.
//
// artifactRoot may be empty, which makes the artifact route answer 404 for everything — the
// harness then proves only the project-asset leg.
func Mux(dirs map[string]string, artifactRoot string) http.Handler {
	mux := http.NewServeMux()
	state := &AskState{}

	ap, ah := apiv1connect.NewAskOrchiconServiceHandler(Ask{State: state, ArtifactRoot: artifactRoot})
	mux.Handle(ap, ah)
	pp, ph := apiv1connect.NewProjectServiceHandler(&Projects{Dirs: dirs})
	mux.Handle(pp, ph)
	ip, ih := apiv1connect.NewAuthServiceHandler(Identities{})
	mux.Handle(ip, ih)

	// The SPA's session routes are PLAIN HTTP, not Connect (frontend/src/auth/session.ts).
	sessionBody := map[string]any{
		"authenticated": true,
		"identity_id":   "id-fbe2e",
		"tenant_id":     "tnt-fbe2e",
		"username":      "fbe2e",
		"is_admin":      false,
	}
	tokenBody := map[string]any{
		"access_token": "fbe2e-access-token",
		"identity_id":  "id-fbe2e",
		"tenant_id":    "tnt-fbe2e",
		"expires_in":   3600,
	}
	login := func(w http.ResponseWriter, _ *http.Request) {
		// The HttpOnly refresh cookie the real server sets; the SPA exchanges it for a token on a
		// full page load, which is how the browser keeps a live session across a reload.
		http.SetCookie(w, &http.Cookie{Name: "orchicon_refresh", Value: "fbe2e-refresh", Path: "/", HttpOnly: true})
		writeJSON(w, http.StatusOK, tokenBody)
	}
	mux.HandleFunc("/auth/session", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, sessionBody)
	})
	mux.HandleFunc("/auth/local-login", login)
	mux.HandleFunc("/auth/refresh", login)
	mux.HandleFunc("/auth/logout", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	// Conversation artifact markdown — the SAME route the shipped server mounts
	// (internal/api/api.go), so the SPA's URL builder is exercised against the real path shape.
	mux.HandleFunc("/api/v1/ask/conversations/{id}/artifact", func(w http.ResponseWriter, r *http.Request) {
		serveFixtureArtifact(w, r, artifactRoot)
	})

	return withFallback(withPlaneHeader(mux))
}

// WrittenProjectMDPath is the project-relative `.md` a scripted `project` turn reports writing.
const WrittenProjectMDPath = "notes/agent-written.md"

// ArtifactPlanName is the ONE basename the fixture's artifact route will serve.
const ArtifactPlanName = "plan.md"

// serveFixtureArtifact answers GET /api/v1/ask/conversations/{id}/artifact?path=...
//
// WHAT IS NOT REAL. The shipped handler (internal/askorchicon/artifact_http.go) resolves the
// conversation through the DB and authorises the caller against its tenant, neither of which this
// plane has. Containment and tenant isolation are therefore proven by the GO tests
// (internal/askorchicon/artifact_http_test.go), not here. What the browser leg proves is the other
// half: that the SPA builds this URL from a written absolute `.md` and the Designer renders what
// comes back.
//
// The refusals are still real refusals, just a narrower rule: only ConvID, and only the one
// allowlisted basename, resolved inside the artifact root. Anything else is a 404.
func serveFixtureArtifact(w http.ResponseWriter, r *http.Request, artifactRoot string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := r.PathValue("id")
	reqPath := r.URL.Query().Get("path")
	if artifactRoot == "" || id != ConvID || filepath.Base(reqPath) != ArtifactPlanName || !artifactPathSafe(reqPath) {
		http.NotFound(w, r)
		return
	}
	body, err := os.ReadFile(filepath.Join(artifactRoot, id, ArtifactPlanName))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	_, _ = io.WriteString(w, string(body))
}

// artifactPathSafe rejects an empty path, a NUL, or any ".." segment under either separator —
// the same lexical guard the real handler runs before it resolves.
func artifactPathSafe(reqPath string) bool {
	if reqPath == "" || strings.ContainsRune(reqPath, 0) {
		return false
	}
	for _, seg := range strings.FieldsFunc(reqPath, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return false
		}
	}
	return true
}

// withFallback answers any unrouted Connect procedure with a ZERO message.
//
// The SPA shell polls services the file browser never touches (audit events, provider catalogs,
// work-item lists, adapter kinds). Without this the mux 404s them, React Query surfaces the error,
// and the page behind the rail never settles — which would make every file-browser assertion
// flaky for a reason that has nothing to do with the file browser. Returning `{}` decodes as the
// response message's zero value, which is exactly "an empty tenant".
//
// It only catches procedures that are NOT already registered above, so the file RPCs always reach
// their real implementations.
func withFallback(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/orchicon.api.v1.") {
			next.ServeHTTP(w, r)
			return
		}
		rec := &probeRecorder{ResponseWriter: w, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		if rec.wrote {
			return
		}
		// Unrouted procedure: a zero (empty) response message.
		writeJSON(w, http.StatusOK, map[string]any{})
	})
}

// probeRecorder notices whether the wrapped mux actually handled the request.
//
// "Handled" deliberately excludes Connect's 501 Unimplemented: every service registered above is
// wired through the generated handler constructor, which answers unimplemented METHODS with 501.
// Those are exactly the "an empty tenant" probes the file browser does not care about, so they are
// swallowed and answered as a zero message instead — otherwise React Query surfaces the error, the
// shell behind the rail never settles, and file-browser assertions fail for an unrelated reason.
type probeRecorder struct {
	http.ResponseWriter
	code      int
	wrote     bool
	swallowed bool
}

func (p *probeRecorder) WriteHeader(code int) {
	p.code = code
	if code == http.StatusNotImplemented {
		// Suppress the 501 entirely: nothing has been written downstream yet, so withFallback can
		// still emit a clean 200 + `{}`.
		p.swallowed = true
		return
	}
	if code != http.StatusNotFound {
		p.wrote = true
	}
	p.ResponseWriter.WriteHeader(code)
}

func (p *probeRecorder) Write(b []byte) (int, error) {
	if p.swallowed {
		return len(b), nil
	}
	p.wrote = true
	return p.ResponseWriter.Write(b)
}

// Flush forwards a stream's flush to the wrapped writer.
//
// THIS IS LOAD-BEARING, NOT DECORATION. A SERVER-STREAMING Connect handler asserts
// http.Flusher on its ResponseWriter and refuses to run without it: wrapping a writer for
// observation must not silently strip an interface the handler depends on. Before ChatStream
// existed the recorder never saw a streaming response, so the gap stayed invisible; the first
// streamed turn failed with "does not implement http.Flusher" — which reads as a plane fault
// but is a fixture fault.
func (p *probeRecorder) Flush() {
	if f, ok := p.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets net/http and any middleware reach through to the real writer.
func (p *probeRecorder) Unwrap() http.ResponseWriter { return p.ResponseWriter }

// withPlaneHeader stamps every response so the spec can prove it was served here.
func withPlaneHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(PlaneHeader, PlaneHeaderValue)
		// The SPA is served from a different origin (the vite dev server on :5175) in some runs;
		// the proxy normally makes this same-origin, but the header costs nothing and removes a
		// whole class of "works via proxy, fails direct" surprises.
		w.Header().Set("Access-Control-Allow-Origin", "*")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
