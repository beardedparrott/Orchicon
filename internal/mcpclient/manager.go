package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/beardedparrott/orchicon/internal/mediatype"
)

// ToolDef mirrors the native tool-registry definition shape (the orchicon adapter converts to
// orchicon.ToolDef).
type ToolDef struct {
	Name        string
	Description string
	ParamsJSON  string
	// ServerID is the owning ServerSpec.ID (for provenance/counting when Name
	// uses a sanitized ServerSpec.Name or a hash-capped prefix).
	ServerID string
	// UpstreamName is the tool's own name on its server (Name is the wire name, which may be
	// namespaced, capped or hashed). The MCP gateway presents this one to the model.
	UpstreamName string
}

// Media is ONE image an MCP tool produced, separated from the text of its result.
//
// WHY IT IS ITS OWN TYPE RATHER THAN scheduler.ChatAttachment: mcpclient is the leaf-level client and
// must not import the scheduler. Callers (the orchicon Ask adapter, the askorchicon collector) convert
// Media into the neutral shape at the boundary — the same way ToolDef is converted to orchicon.ToolDef.
type Media struct {
	// Name is a usable file name (already path-sanitised by the server's own URI when it has one,
	// otherwise "image-<n><ext>"). It is what a client shows and what the blob ref ends with.
	Name string
	// MimeType is the image type as the server declared it ("image/png", "image/webp", ...).
	MimeType string
	// Data is the RAW image bytes. go-sdk's ImageContent.Data and ResourceContents.Blob are decoded
	// from base64 on unmarshal, so this is bytes, not a base64 string.
	Data []byte
}

// RichResult is what a tool call actually produced: TEXT for the model plus the IMAGES it emitted.
//
// Keeping them apart is the whole point. Before this, RenderResult json.Marshal'ed every non-text
// content into the text, so a PNG became a base64 JSON blob sitting in the model's context — megabytes
// of noise that taught the model nothing and cost tokens on every subsequent turn.
type RichResult struct {
	// Text is the human/model-readable output, with a `[image: name (mime, N bytes)]` placeholder
	// wherever an image was extracted. The model still learns an image was produced.
	Text string
	// Media holds the extracted images, in result order.
	Media []Media
}

// Manager owns the MCP client connections for one session/execution: connections are
// established lazily at session start (never at control-plane boot).
type Manager struct {
	log *slog.Logger

	mu         sync.Mutex
	conns      map[string]*serverConn // by server id
	toolToConn map[string]*serverConn // by wire tool name (O(1) routing)
	connOrder  []string               // deterministic defs order
	defs       []ToolDef              // cached discovery result (all servers)
	started    bool
	closed     bool
	// failures records, per server, why it is NOT part of defs. ONE UNSTARTABLE SERVER MUST NOT COST
	// THE REST OF THE SURFACE (see Start), so a failure is a recorded fact rather than an abort.
	failures []ServerFailure
}

// ServerFailure is one server that could not be started, and why.
type ServerFailure struct {
	// ServerID is the resolved definition id (the same id the provenance log names).
	ServerID string
	// Transport is "stdio" or "streamable-http".
	Transport string
	// Err is the failure, already carrying the server id and the phase that failed
	// (spawn / connect / tool discovery).
	Err error
}

// Error renders the failure for a log line without repeating the id twice.
func (f ServerFailure) Error() string {
	if f.Err == nil {
		return f.ServerID + ": unknown failure"
	}
	return f.Err.Error()
}

// serverConn is one live connection: the go-sdk client + session + the
// spec it came from.
type serverConn struct {
	spec     ServerSpec
	client   *mcp.Client
	session  *mcp.ClientSession
	rawTools []*mcp.Tool
	defs     []ToolDef
	// toolName maps the capped wire mcp__<server>__<tool> name back to the
	// upstream server tool name.
	toolName map[string]string
}

// NewManager returns an idle Manager (no connections, nothing spawned).
func NewManager(log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{
		log:        log,
		conns:      make(map[string]*serverConn),
		toolToConn: make(map[string]*serverConn),
	}
}

// Its failure is recorded in Failures() for the caller to log and for the model to be told about,
// and the error is returned ONLY when the surface is genuinely empty — no specs at all.
func (m *Manager) Start(ctx context.Context, specs []ServerSpec) ([]ToolDef, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("mcp client: manager closed")
	}
	if m.started {
		return m.defs, nil
	}
	m.started = true

	var defs []ToolDef
	usedServers := make(map[string]bool, len(specs))
	usedTools := make(map[string]bool)
	for _, spec := range specs {
		conn, err := m.connectOne(ctx, spec)
		if err != nil {
			// RECORD, DO NOT ABORT. The next server may be perfectly healthy, and its tools are
			// worth more than the tidy all-or-nothing failure this used to produce.
			f := ServerFailure{ServerID: spec.ID, Transport: string(spec.TransportType()), Err: err}
			m.failures = append(m.failures, f)
			m.log.Warn("mcp: a server could not be started — its tools are absent from this session, the rest of the surface is unaffected",
				"server", spec.ID, "transport", f.Transport, "error", err,
				"started", len(m.connOrder), "failed", len(m.failures), "remaining", len(specs)-len(m.connOrder)-len(m.failures))
			continue
		}
		serverSeg := allocateServerNamespace(spec, usedServers)
		conn.toolName = make(map[string]string, len(conn.rawTools))
		for _, t := range conn.rawTools {
			if t == nil || t.Name == "" {
				continue
			}
			wire := wireToolName(serverSeg, spec.ID, t.Name, usedTools)
			conn.toolName[wire] = t.Name
			m.toolToConn[wire] = conn
			def := ToolDef{Name: wire, Description: t.Description, ServerID: spec.ID, UpstreamName: t.Name}
			if t.InputSchema != nil {
				if schema, serr := json.Marshal(t.InputSchema); serr == nil {
					def.ParamsJSON = string(schema)
				}
			}
			conn.defs = append(conn.defs, def)
		}
		conn.rawTools = nil
		m.conns[spec.ID] = conn
		m.connOrder = append(m.connOrder, spec.ID)
		defs = append(defs, conn.defs...)
		m.log.Info("mcp: server started", "server", spec.ID, "namespace", serverSeg, "tools", len(conn.defs))
	}
	m.defs = defs
	// THE SURFACE IS EMPTY AND THAT IS NOT A PARTIAL FAILURE.
	if len(specs) > 0 && len(m.connOrder) == 0 {
		return nil, fmt.Errorf("no MCP server could be started (%d failed): %w", len(m.failures), m.failures[0].Err)
	}
	return defs, nil
}

// Failures returns the servers that could not be started, in spec order.
func (m *Manager) Failures() []ServerFailure {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ServerFailure, len(m.failures))
	copy(out, m.failures)
	return out
}

// connectOne dials one server (connect + tools/list) under a timeout.
func (m *Manager) connectOne(ctx context.Context, spec ServerSpec) (*serverConn, error) {
	return m.connectWithLegacyRetry(ctx, spec)
}

// Defs returns the discovered tool definitions (all servers), merged into the native tool registry
// as mcp__<server>__<tool>.
func (m *Manager) Defs() []ToolDef {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ToolDef, len(m.defs))
	copy(out, m.defs)
	return out
}

// Execute routes a tool call to the owning server connection with a per-call timeout and honors
// context cancellation, returning the TEXT half of the result. Images are dropped from the returned
// string (they used to be json.Marshal'ed into it as base64) — callers that need them use ExecuteRich.
func (m *Manager) Execute(ctx context.Context, name string, argsJSON string) (string, error) {
	r, err := m.ExecuteRich(ctx, name, argsJSON)
	if err != nil {
		return "", err
	}
	return r.Text, nil
}

// ExecuteRich is Execute with the images kept: it routes the call the same way, then splits the result
// into text (with placeholders) and *Media. Errors are identical to Execute's, so a caller may use
// either without changing its error handling.
func (m *Manager) ExecuteRich(ctx context.Context, name string, argsJSON string) (RichResult, error) {
	conn := m.connFor(name)
	if conn == nil {
		return RichResult{}, fmt.Errorf("mcp tool %q: unknown tool (not discovered at session start or server not selected)", name)
	}
	tool, ok := conn.toolName[name]
	if !ok {
		return RichResult{}, fmt.Errorf("mcp tool %q: unknown tool on server %q", name, conn.spec.ID)
	}

	var args map[string]any
	if strings.TrimSpace(argsJSON) != "" {
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return RichResult{}, fmt.Errorf("mcp tool %q: invalid arguments: %w", name, err)
		}
	}

	timeout := toolTimeout(conn.spec)
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	res, err := conn.session.CallTool(callCtx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return RichResult{}, fmt.Errorf("mcp tool %q: timed out after %s on server %q", name, timeout, conn.spec.ID)
		}
		if errors.Is(err, context.Canceled) {
			return RichResult{}, fmt.Errorf("mcp tool %q: cancelled", name)
		}
		return RichResult{}, fmt.Errorf("mcp tool %q: call failed on server %q: %w", name, conn.spec.ID, err)
	}
	r := RenderRichResult(res)
	if res != nil && res.IsError {
		// The text is kept in the message because an error result often carries the only useful detail
		// ("sprite not found"), but its IMAGES are deliberately not part of the error.
		return RichResult{}, fmt.Errorf("mcp tool %q: server error: %s", name, r.Text)
	}
	return r, nil
}

// connFor returns the connection that owns a wire tool name (nil if unknown).
func (m *Manager) connFor(name string) *serverConn {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.toolToConn[name]; c != nil {
		return c
	}
	return nil
}

// Close tears down every connection: remote (HTTP) connections close cleanly, stdio children are
// terminated (the go-sdk CommandTransport Close: close stdin → SIGTERM → SIGKILL).
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return m.teardownLocked()
}

func (m *Manager) teardownLocked() error {
	var firstErr error
	for _, id := range m.connOrder {
		conn := m.conns[id]
		if conn == nil || conn.session == nil {
			continue
		}
		if err := conn.session.Close(); err != nil {
			m.log.Warn("mcp client: session close failed", "server", id, "err", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	m.conns = make(map[string]*serverConn)
	m.toolToConn = make(map[string]*serverConn)
	m.connOrder = nil
	return firstErr
}

// RenderResult renders a CallToolResult into a plain-text string the model can read. Images are
// represented by a short placeholder, never by their bytes: this function is the text side of the
// result and the only thing that reaches model context.
func RenderResult(res *mcp.CallToolResult) string {
	return RenderRichResult(res).Text
}

// RenderRichResult splits a CallToolResult into text + images (the D3 rules):
//
//   - *mcp.TextContent → text, as today.
//   - *mcp.ImageContent → ALWAYS extracted into Media (named "image-<n><ext>"), leaving a
//     `[image: name (mime, N bytes)]` placeholder in the text so the model still knows an image was
//     produced. This is the aseprite/pixellab case that used to dump base64 JSON into context.
//   - *mcp.EmbeddedResource → extracted into Media when it carries a Blob AND its mime type is an
//     image, OR when it is on the non-image FILE allow-list (internal/mediatype: text, pdf, zip,
//     json, gzip, tar, octet-stream) and within mediatype.MaxFileBytes. That blob case is the
//     "attach file" tool output: any MCP tool returning a file artefact (a report generator, a zip
//     writer) yields a named file on the orchicon-native adapter. Any other resource keeps today's
//     behaviour: its Text when it has one, else a JSON marshal (a resource link or a disallowed
//     blob is still legible to the model).
//   - Anything else (AudioContent, ResourceLink, ToolResultContent, ...) → JSON marshal, unchanged.
//     Audio is deliberately out of scope here.
//
// StructuredContent still short-circuits FIRST when present (a structured result is the authoritative
// text), but images are still extracted from Content alongside it — servers that return both, which is
// what aseprite and pixellab do.
func RenderRichResult(res *mcp.CallToolResult) RichResult {
	if res == nil {
		return RichResult{}
	}
	var sb strings.Builder
	media := make([]Media, 0, len(res.Content))
	n := 0 // extraction index, used for the default image name

	writeSep := func() {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
	}
	// writeText appends one rendered line, inserting the separator itself.
	writeText := func(s string) {
		writeSep()
		sb.WriteString(s)
	}
	// addMedia extracts one image and leaves its placeholder in the text.
	addMedia := func(m Media) {
		n++
		if m.Name == "" {
			m.Name = fmt.Sprintf("image-%d%s", n, mediaExtFor(m.MimeType))
		}
		media = append(media, m)
		writeText(fmt.Sprintf("[image: %s (%s, %d bytes)]", m.Name, m.MimeType, len(m.Data)))
	}
	// addFile extracts one allow-listed file artefact, like addMedia but with a file placeholder.
	addFile := func(m Media) {
		n++
		if m.Name == "" {
			m.Name = fmt.Sprintf("file-%d%s", n, mediatype.FileExt(m.MimeType))
		}
		media = append(media, m)
		writeText(fmt.Sprintf("[file: %s (%s, %d bytes)]", m.Name, m.MimeType, len(m.Data)))
	}

	if res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			writeText(string(b))
		}
	}

	for _, c := range res.Content {
		switch v := c.(type) {
		case nil:
			continue
		case *mcp.TextContent:
			if v != nil {
				writeText(v.Text)
			}
		case *mcp.ImageContent:
			if v != nil && len(v.Data) > 0 {
				addMedia(Media{MimeType: v.MIMEType, Data: v.Data})
			}
		case *mcp.EmbeddedResource:
			if v == nil || v.Resource == nil {
				continue
			}
			rc := v.Resource
			if len(rc.Blob) > 0 && strings.HasPrefix(strings.ToLower(strings.TrimSpace(rc.MIMEType)), "image/") {
				addMedia(Media{Name: resourceName(rc.URI), MimeType: rc.MIMEType, Data: rc.Blob})
				continue
			}
			if len(rc.Blob) > 0 && mediatype.IsFile(rc.MIMEType) && int64(len(rc.Blob)) <= mediatype.MaxFileBytes {
				addFile(Media{Name: resourceName(rc.URI), MimeType: rc.MIMEType, Data: rc.Blob})
				continue
			}
			// Not an image resource: keep the previous rendering so text resources and resource links
			// are still legible to the model.
			if rc.Text != "" {
				writeText(rc.Text)
				continue
			}
			if b, err := json.Marshal(rc); err == nil {
				writeText(string(b))
			}
		default:
			if b, err := json.Marshal(c); err == nil {
				writeText(string(b))
			}
		}
	}

	return RichResult{Text: sb.String(), Media: media}
}

// resourceName turns a resource URI into a file name ("file:///tmp/sprite.png" → "sprite.png").
// An empty or unusable URI yields "" so the caller substitutes its own default.
func resourceName(uri string) string {
	u := strings.TrimSpace(uri)
	if u == "" {
		return ""
	}
	if i := strings.LastIndexAny(u, "/\\"); i >= 0 {
		u = u[i+1:]
	}
	// Strip a fragment/query so "sprite.png#frame=2" still names a file.
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	return strings.TrimSpace(u)
}

// mediaExtFor maps an image mime type to an extension without importing the scheduler (mcpclient stays
// a leaf package). The scheduler holds the authoritative mapping; this one only names placeholders.
func mediaExtFor(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	default:
		return ".bin"
	}
}
