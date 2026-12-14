package askorchicon

// artifact_http_test.go — the containment half of AC2. The PURE core
// (openConversationArtifact) is exercised with no database at all, so the traversal/allowlist
// guarantees are proven on every run; the DB-gated handler test (skipped unless ORCHICON_TEST_DSN
// points at a disposable database, same pattern as tool_workitems_test.go) proves the
// tenant-scoped conversation lookup authorizes before the filesystem is touched.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/tenant"
)

// --- helpers ---------------------------------------------------------------------------

func testLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

// convDir lays out <root>/<convID> and writes relPath under it, returning the root list.
func convDir(t *testing.T, convID, relPath string) []string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, convID)
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, relPath)), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, relPath), []byte("# artifact\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return []string{root}
}

// openArtifact calls the pure core. The file is closed at TEST END, not here: a defer in this
// helper would close it before the caller reads it.
func openArtifact(t *testing.T, roots []string, convID, reqPath string) (*os.File, error) {
	t.Helper()
	f, _, err := openConversationArtifact(roots, convID, reqPath)
	if f != nil {
		t.Cleanup(func() { _ = f.Close() })
	}
	return f, err
}

// --- core: the happy path -------------------------------------------------------------

func TestOpenConversationArtifactServesContainedMarkdown(t *testing.T) {
	roots := convDir(t, "conv1", "design.md")
	f, err := openArtifact(t, roots, "conv1", "design.md")
	if err != nil {
		t.Fatalf("contained .md must be served, got %v", err)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "# artifact\n" {
		t.Fatalf("body = %q, want the file's content", string(data))
	}

	// A nested relative path inside the conversation dir is fine, and so is .mdx.
	roots2 := convDir(t, "conv2", "notes/design.mdx")
	if _, err := openArtifact(t, roots2, "conv2", "notes/design.mdx"); err != nil {
		t.Fatalf("nested .mdx must be served, got %v", err)
	}

	// The SECOND root (the agy sibling) serves what the first root does not have: rootA has the
	// conversation directory but no file; rootB has the file.
	rootA := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootA, "conv3"), 0o755); err != nil {
		t.Fatal(err)
	}
	rootB := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootB, "conv3"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootB, "conv3", "plan.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := openArtifact(t, []string{rootA, rootB}, "conv3", "plan.md"); err != nil {
		t.Fatalf("second root must serve the artifact, got %v", err)
	}

	// An absolute path INSIDE the conversation dir is also served (ResolveWithin's own rule).
	abs := filepath.Join(roots[0], "conv1", "design.md")
	if _, err := openArtifact(t, roots, "conv1", abs); err != nil {
		t.Fatalf("absolute-inside path must be served, got %v", err)
	}
}

// --- core: traversal + allowlist refusals ---------------------------------------------

func TestOpenConversationArtifactRefusals(t *testing.T) {
	roots := convDir(t, "conv1", "design.md")
	// A markdown secret OUTSIDE every conversation dir, for traversal / absolute aims at.
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte("SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		convID  string
		reqPath string
		want    error
	}{
		// The lexical ".." gate fires BEFORE containment, so even a traversal that could land
		// back inside the root is refused (the AC says "rejecting traversal/..").
		{"traversal segment up", "conv1", "../outside.md", ErrArtifactBadPath},
		{"traversal nested", "conv1", "a/../../outside.md", ErrArtifactBadPath},
		{"traversal back to root", "conv1", "./../design.md", ErrArtifactBadPath},
		{"traversal backslash", "conv1", `..\outside.md`, ErrArtifactBadPath},
		// Absolute paths: ResolveWithin refuses anything outside the conversation dir.
		{"absolute outside every root", "conv1", outside, ErrArtifactTraversal},
		{"absolute other conversation", "conv1", filepath.Join(roots[0], "conv2", "plan.md"), ErrArtifactTraversal},
		// The extension gate runs BEFORE the filesystem, so a non-markdown absolute path is
		// refused as 415 and never even resolves.
		{"absolute non-markdown", "conv1", "/etc/passwd", ErrArtifactBadExt},
		// Conversation ids must be a single safe segment.
		{"convID dotdot", "..", "design.md", ErrArtifactBadConvID},
		{"convID empty", "", "design.md", ErrArtifactBadConvID},
		{"convID dot", ".", "design.md", ErrArtifactBadConvID},
		{"convID with slash", "a/b", "design.md", ErrArtifactBadConvID},
		{"convID backslash", `a\b`, "design.md", ErrArtifactBadConvID},
		// Path validation.
		{"path empty", "conv1", "", ErrArtifactBadPath},
		{"path NUL", "conv1", "design\x00.md", ErrArtifactBadPath},
		// Extension allowlist: markdown + file artefacts only (task 4/11 widened the list: .txt is
		// now served, so the refusal cases use a type on NEITHER list).
		{"ext exe", "conv1", "payload.exe", ErrArtifactBadExt},
		{"ext png", "conv1", "pic.png", ErrArtifactBadExt},
		{"ext none", "conv1", "Makefile", ErrArtifactBadExt},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := openArtifact(t, roots, tc.convID, tc.reqPath)
			if err == nil {
				_ = f.Close()
				t.Fatalf("expected refusal %v, got a file", tc.want)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			// Whatever the refusal, neither the message nor the status may leak a filesystem
			// path, and every refusal is a 4xx (only unexpected I/O is 500).
			if msg := artifactErrMessage(err); strings.Contains(msg, roots[0]) ||
				strings.Contains(msg, "SECRET") || strings.Contains(msg, "outside") {
				t.Fatalf("error message leaks a path: %q", msg)
			}
			if st := artifactHTTPStatus(err); st < 400 || st >= 500 {
				t.Fatalf("status for %v = %d, want a 4xx", err, st)
			}
		})
	}
}

func TestOpenConversationArtifactSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "conv1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(outside, []byte("SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.md")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	if _, _, err := openConversationArtifact([]string{root}, "conv1", "link.md"); !errors.Is(err, ErrArtifactTraversal) {
		t.Fatalf("symlink escape: err = %v, want ErrArtifactTraversal", err)
	}

	// A symlink that stays INSIDE the conversation dir is allowed (ResolveWithin's own rule).
	inner := filepath.Join(dir, "inner.md")
	if err := os.WriteFile(inner, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(inner, filepath.Join(dir, "alias.md")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	f, err := openArtifact(t, []string{root}, "conv1", "alias.md")
	if err != nil {
		t.Fatalf("inner symlink must be served, got %v", err)
	}
	data, _ := io.ReadAll(f)
	if string(data) != "ok" {
		t.Fatalf("body = %q, want %q", string(data), "ok")
	}
}

func TestOpenConversationArtifactMissingAndNonRegular(t *testing.T) {
	root := t.TempDir()
	// Conversation dir exists but the file does not.
	if err := os.MkdirAll(filepath.Join(root, "conv1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := openArtifact(t, []string{root}, "conv1", "absent.md"); !errors.Is(err, ErrArtifactNotFound) {
		t.Fatalf("missing file: err = %v, want ErrArtifactNotFound", err)
	}
	// Conversation dir itself absent: still NotFound (NOT a traversal refusal).
	if _, err := openArtifact(t, []string{root}, "no-such-conv", "x.md"); !errors.Is(err, ErrArtifactNotFound) {
		t.Fatalf("missing conv dir: err = %v, want ErrArtifactNotFound", err)
	}
	// The target is a DIRECTORY, not a regular file.
	dirTarget := filepath.Join(root, "conv1", "adir.md")
	if err := os.MkdirAll(dirTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openConversationArtifact([]string{root}, "conv1", "adir.md"); !errors.Is(err, ErrArtifactNotRegular) {
		t.Fatalf("directory target: err = %v, want ErrArtifactNotRegular", err)
	}
}

func TestOpenConversationArtifactTooLarge(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "conv1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big.md")
	if err := os.WriteFile(big, make([]byte, maxArtifactBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openConversationArtifact([]string{root}, "conv1", "big.md"); !errors.Is(err, ErrArtifactTooLarge) {
		t.Fatalf("oversized artifact: err = %v, want ErrArtifactTooLarge", err)
	}
}

func TestArtifactContentPathIsBasenameOnly(t *testing.T) {
	for in, want := range map[string]string{
		"design.md":       "design.md",
		"notes/design.md": "design.md",
		`notes\design.md`: "design.md",
		"/abs/path/x.mdx": "x.mdx",
		"":                "artifact.md",
		`dir\..`:          "artifact.md",
	} {
		if got := artifactContentPath(in); got != want {
			t.Fatalf("artifactContentPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// --- handler: validation + auth refusals (no DB needed) --------------------------------

func artifactTestService() *Service {
	return &Service{log: testLogger()}
}

func authCtx(tenantID string) context.Context {
	return auth.WithIdentity(tenant.WithID(context.Background(), tenantID),
		auth.ResolvedIdentity{TenantID: tenantID, IdentityID: "id1"})
}

func doArtifactRequest(t *testing.T, svc *Service, ctx context.Context, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, nil)
	r = r.WithContext(ctx)
	mux := http.NewServeMux()
	mux.Handle("/api/v1/ask/conversations/{id}/artifact", svc.ArtifactHandler())
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func TestArtifactHandlerValidationRefusals(t *testing.T) {
	svc := artifactTestService()

	cases := []struct {
		name   string
		ctx    context.Context
		method string
		target string
		want   int
	}{
		{"unauthenticated", context.Background(), http.MethodGet, "/api/v1/ask/conversations/c1/artifact?path=a.md", http.StatusUnauthorized},
		{"identity/tenant mismatch", auth.WithIdentity(tenant.WithID(context.Background(), "t1"), auth.ResolvedIdentity{TenantID: "t2"}), http.MethodGet, "/api/v1/ask/conversations/c1/artifact?path=a.md", http.StatusUnauthorized},
		{"path missing", authCtx("t1"), http.MethodGet, "/api/v1/ask/conversations/c1/artifact", http.StatusBadRequest},
		{"path traversal", authCtx("t1"), http.MethodGet, "/api/v1/ask/conversations/c1/artifact?path=../secret.md", http.StatusBadRequest},
		{"path NUL", authCtx("t1"), http.MethodGet, "/api/v1/ask/conversations/c1/artifact?path=a%00.md", http.StatusBadRequest},
		{"ext png", authCtx("t1"), http.MethodGet, "/api/v1/ask/conversations/c1/artifact?path=pic.png", http.StatusUnsupportedMediaType},
		{"ext exe", authCtx("t1"), http.MethodGet, "/api/v1/ask/conversations/c1/artifact?path=payload.exe", http.StatusUnsupportedMediaType},
		{"non-GET", authCtx("t1"), http.MethodPost, "/api/v1/ask/conversations/c1/artifact?path=a.md", http.StatusMethodNotAllowed},
		{"valid md but no pool", authCtx("t1"), http.MethodGet, "/api/v1/ask/conversations/c1/artifact?path=a.md", http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := doArtifactRequest(t, svc, tc.ctx, tc.method, tc.target)
			if w.Code != tc.want {
				t.Fatalf("%s %s: status = %d (body %q), want %d", tc.method, tc.target, w.Code, w.Body.String(), tc.want)
			}
		})
	}
}

// TestArtifactHandlerRejectsUnsafeConvID sets the path wildcard directly, because ServeMux cleans
// a literal ".." segment out of the URL before it ever reaches the handler.
func TestArtifactHandlerRejectsUnsafeConvID(t *testing.T) {
	svc := artifactTestService()
	for _, id := range []string{"", "..", "a/b", `a\b`} {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/ask/conversations/c1/artifact?path=a.md", nil)
		r = r.WithContext(authCtx("t1"))
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		svc.ArtifactHandler().ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("convID %q: status = %d (body %q), want 400", id, w.Code, w.Body.String())
		}
	}
}

// --- handler: DB-gated happy path + tenant isolation -----------------------------------

func TestArtifactHandlerServesAndIsolatesTenantsDB(t *testing.T) {
	pool := workItemKindTestPool(t)
	ctx := context.Background()

	// A conversation owned by the test tenant.
	ttx, err := pool.BeginTenantTx(ctx, workItemKindTestTenant)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	conv, err := db.CreateConversation(ctx, ttx.Tx, db.ConversationRow{
		ID: db.NewID(), TenantID: workItemKindTestTenant, Title: "artifact test", ModelRef: "m",
	})
	if err != nil {
		ttx.Rollback(ctx)
		t.Fatalf("create conversation: %v", err)
	}
	if err := ttx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	root := t.TempDir()
	dir := filepath.Join(root, conv.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plan.md"), []byte("# Plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc := &Service{pool: pool, log: testLogger()}
	svc.SetArtifactRoots(func() []string { return []string{root} })

	// Happy path (relative): 200 + markdown body + the sandbox CSP + the hardening headers.
	w := doArtifactRequest(t, svc, authCtx(workItemKindTestTenant), http.MethodGet,
		"/api/v1/ask/conversations/"+conv.ID+"/artifact?path=plan.md")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d (body %q), want 200", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Fatalf("Content-Type = %q, want text/markdown", ct)
	}
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Fatalf("CSP = %q, want it to sandbox the artifact", csp)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-cache" {
		t.Fatalf("Cache-Control = %q, want private, no-cache", cc)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", w.Header().Get("X-Content-Type-Options"))
	}
	if body := w.Body.String(); body != "# Plan\n" {
		t.Fatalf("body = %q, want the artifact's content", body)
	}
	if strings.Contains(w.Body.String(), root) {
		t.Fatal("response body leaks the filesystem root")
	}

	// Happy path (ABSOLUTE path inside the conversation dir): ResolveWithin accepts it.
	w = doArtifactRequest(t, svc, authCtx(workItemKindTestTenant), http.MethodGet,
		"/api/v1/ask/conversations/"+conv.ID+"/artifact?path="+filepath.Join(dir, "plan.md"))
	if w.Code != http.StatusOK {
		t.Fatalf("absolute-path status = %d (body %q), want 200", w.Code, w.Body.String())
	}

	// Tenant isolation: the SAME conversation id, requested under a DIFFERENT tenant, is 404 —
	// the tenant-scoped lookup never sees another tenant's row.
	w = doArtifactRequest(t, svc, authCtx("tnt_other_artifact"), http.MethodGet,
		"/api/v1/ask/conversations/"+conv.ID+"/artifact?path=plan.md")
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant conversation: status = %d (body %q), want 404", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), root) {
		t.Fatal("refusal body leaks the filesystem root")
	}

	// A nonexistent conversation is also 404 (a probe cannot enumerate conversation ids).
	w = doArtifactRequest(t, svc, authCtx(workItemKindTestTenant), http.MethodGet,
		"/api/v1/ask/conversations/"+db.NewID()+"/artifact?path=plan.md")
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing conversation: status = %d, want 404", w.Code)
	}
}

// --- task 4/11 AC3: file artefacts are served as downloads --------------------------

// TestServeArtifactFilePDFIsADownload pins the response contract of the extracted serve core:
// a stored PDF is served with its mapped Content-Type and Content-Disposition: attachment;
// markdown keeps its inline rendering with NO disposition.
func TestServeArtifactFilePDFIsADownload(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "conv1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	pdf := []byte("%PDF-1.4 fake report")
	if err := os.WriteFile(filepath.Join(dir, "report.pdf"), pdf, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "design.md"), []byte("# plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	roots := []string{root}

	f, info, err := openConversationArtifact(roots, "conv1", "report.pdf")
	if err != nil {
		t.Fatalf("open pdf: %v", err)
	}
	defer f.Close()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/ask/conversations/conv1/artifact?path=report.pdf", nil)
	rec := httptest.NewRecorder()
	serveArtifactFile(rec, req, "report.pdf", info, f)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("Content-Type = %q, want application/pdf", ct)
	}
	cd := rec.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, "attachment") || !strings.Contains(cd, "report.pdf") {
		t.Errorf("Content-Disposition = %q, want attachment with filename report.pdf", cd)
	}
	if got := rec.Body.String(); got != string(pdf) {
		t.Errorf("body = %q, want the pdf bytes", got)
	}

	// Markdown stays inline: text/markdown and NO disposition.
	md, mdInfo, err := openConversationArtifact(roots, "conv1", "design.md")
	if err != nil {
		t.Fatalf("open md: %v", err)
	}
	defer md.Close()
	rec2 := httptest.NewRecorder()
	serveArtifactFile(rec2, httptest.NewRequest(http.MethodGet, "/api/v1/ask/conversations/conv1/artifact?path=design.md", nil), "design.md", mdInfo, md)
	if ct := rec2.Header().Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
		t.Errorf("markdown Content-Type = %q, want text/markdown; charset=utf-8", ct)
	}
	if cd := rec2.Header().Get("Content-Disposition"); cd != "" {
		t.Errorf("markdown got Content-Disposition %q, want none", cd)
	}

	// A disallowed extension is still refused by the core.
	if _, _, err := openConversationArtifact(roots, "conv1", "payload.exe"); !errors.Is(err, ErrArtifactBadExt) {
		t.Errorf("payload.exe err = %v, want ErrArtifactBadExt", err)
	}
}
