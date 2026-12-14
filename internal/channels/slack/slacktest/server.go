// Package slacktest is the fake Slack platform used by tests (Messaging epic, task 8/11).
//
// It serves the Web API methods the connector calls plus a local Socket Mode websocket, so the
// REAL connector can be driven end-to-end with no network: apps.connections.open returns a
// ws:// URL to this server, envelopes are injected by the test, and every ack is recorded.
//
// TEST-ONLY: production code must never import this package.
package slacktest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Identity fixtures. These are the values the fake reports through auth.test and friends.
const (
	TeamName   = "Orchicon Test"
	TeamID     = "TTEAM"
	BotUserID  = "UBOT"
	BotID      = "BBOT"
	AppID      = "AAPP"
	BotToken   = "xoxb-fake-bot"
	AppToken   = "xapp-1-fake-app"
	UserToken  = "xoxp-fake-user"
	TestUserID = "UTEST"
)

// Call is one recorded Web API call. Token is the token CLASS only ("bot"/"app"/"user") — the
// fake never stores the token value.
type Call struct {
	Method string
	Token  string
	Form   url.Values
	JSON   map[string]any
}

// Ack is one recorded Socket Mode ack.
type Ack struct {
	EnvelopeID string
	Payload    json.RawMessage
	At         time.Time
}

// Message is one stored chat message.
type Message struct {
	TS       string
	User     string
	BotID    string
	Text     string
	Blocks   json.RawMessage
	ThreadTS string
	Files    []FileMeta
}

// FileMeta is a file reference embedded in a message.
type FileMeta struct {
	ID       string
	Name     string
	MIME     string
	Size     int64
	Download string
}

// CompletedUpload is one recorded files.completeUploadExternal.
type CompletedUpload struct {
	ChatRef string
	Name    string
	MIME    string
	Data    []byte
}

type rateLimitState struct {
	method     string
	remain     int
	retryAfter time.Duration
}

// Server is the fake Slack: Web API + Socket Mode websocket in one httptest server.
type Server struct {
	URL string // http base ending in "/api/"

	srv *httptest.Server

	mu         sync.Mutex
	calls      []Call
	messages   map[string][]*Message // channel id -> ordered messages
	files      map[string]*fileRec   // file id -> stored bytes/meta
	uploads    []CompletedUpload
	pendingUp  map[string]string // upload file id -> filename (set by getUploadURLExternal)
	authErrs   map[string]string // token -> error code to return
	rateLimits []*rateLimitState
	seq        int64

	// Socket state.
	conns     map[*wsConn]bool
	queued    []any // envelopes queued before the first connection
	sentEnvs  map[string]time.Time
	delivered map[string]bool // envelopes actually written to a live socket
	acks      []Ack
	acksCond  chan struct{} // signalled on every ack
	connsN    int           // total dials of apps.connections.open
	wsDials   int           // total websocket connections
	upgrader  websocket.Upgrader
}

type fileRec struct {
	name, mime string
	data       []byte
}

type wsConn struct {
	conn *websocket.Conn
	send chan []byte
	done chan struct{}
}

// Option configures the fake.
type Option func(*Server)

// WithAuthError makes auth.test / apps.connections.open fail for the given token with code.
func WithAuthError(token, code string) Option {
	return func(s *Server) { s.authErrs[token] = code }
}

// WithRateLimit makes the first n calls to method answer HTTP 429 + Retry-After.
func WithRateLimit(method string, n int, retryAfter time.Duration) Option {
	return func(s *Server) {
		s.rateLimits = append(s.rateLimits, &rateLimitState{method: method, remain: n, retryAfter: retryAfter})
	}
}

// New builds a fresh fake server; it is closed with the test.
func New(t testing.TB, opts ...Option) *Server {
	s := &Server{
		messages:  map[string][]*Message{},
		files:     map[string]*fileRec{},
		pendingUp: map[string]string{},
		authErrs:  map[string]string{},
		conns:     map[*wsConn]bool{},
		sentEnvs:  map[string]time.Time{},
		delivered: map[string]bool{},
		acksCond:  make(chan struct{}),
		upgrader:  websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }},
	}
	for _, o := range opts {
		o(s)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/", s.handleAPI)
	mux.HandleFunc("/upload/", s.handleUpload)
	mux.HandleFunc("/files-pri/", s.handleDownload)
	mux.HandleFunc("/link/", s.handleSocket)
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	s.URL = s.srv.URL + "/api/"
	return s
}

// Close shuts the server down.
func (s *Server) Close() {
	s.srv.Close()
}

// Calls returns every recorded Web API call, in order.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

// Connections returns how many websocket connections have been dialled.
func (s *Server) Connections() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.wsDials
}

// AppConnectionsOpenCalls counts apps.connections.open calls.
func (s *Server) AppConnectionsOpenCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.calls {
		if c.Method == "apps.connections.open" {
			n++
		}
	}
	return n
}

// --- Web API -------------------------------------------------------------------

func (s *Server) record(c Call) {
	s.mu.Lock()
	s.calls = append(s.calls, c)
	s.mu.Unlock()
}

func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request) {
	method := strings.TrimPrefix(r.URL.Path, "/api/")
	var form url.Values
	var body map[string]any
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if r.Method == http.MethodPost {
		ct := r.Header.Get("Content-Type")
		if strings.Contains(ct, "application/json") {
			raw, _ := io.ReadAll(r.Body)
			body = map[string]any{}
			_ = json.Unmarshal(raw, &body)
		} else {
			_ = r.ParseForm()
			form = r.PostForm
		}
	} else {
		form = r.URL.Query()
	}
	token := form.Get("token")
	if token == "" {
		token = bearer
	}
	tokClass := "unknown"
	switch {
	case strings.HasPrefix(token, "xoxb-"):
		tokClass = "bot"
	case strings.HasPrefix(token, "xapp-"):
		tokClass = "app"
	case strings.HasPrefix(token, "xoxp-"):
		tokClass = "user"
	}
	rec := Call{Method: method, Token: tokClass, Form: form, JSON: body}
	s.record(rec)

	// Rate limiting (first n calls to the method).
	s.mu.Lock()
	for _, rl := range s.rateLimits {
		if rl.method == method && rl.remain > 0 {
			rl.remain--
			after := rl.retryAfter
			s.mu.Unlock()
			w.Header().Set("Retry-After", fmt.Sprintf("%d", int(after.Seconds())+1))
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"ok":false,"error":"ratelimited"}`))
			return
		}
	}
	s.mu.Unlock()

	var handler func(w http.ResponseWriter, r *http.Request, token string, form url.Values, body map[string]any)
	switch method {
	case "auth.test":
		handler = s.handleAuthTest
	case "apps.connections.open":
		handler = s.handleConnectionsOpen
	case "chat.postMessage":
		handler = s.handleChatPost
	case "chat.update":
		handler = s.handleChatUpdate
	case "conversations.open":
		handler = s.handleConversationsOpen
	case "conversations.history":
		handler = s.handleConversationsHistory
	case "files.getUploadURLExternal":
		handler = s.handleGetUploadURL
	case "files.completeUploadExternal":
		handler = s.handleCompleteUpload
	case "files.info":
		handler = s.handleFilesInfo
	default:
		writeErr(w, "unknown_method")
		return
	}
	handler(w, r, token, form, body)
}

func (s *Server) authErrFor(token string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	code, ok := s.authErrs[token]
	return code, ok
}

func (s *Server) handleAuthTest(w http.ResponseWriter, _ *http.Request, token string, _ url.Values, _ map[string]any) {
	if code, ok := s.authErrFor(token); ok {
		writeErr(w, code)
		return
	}
	user := "orchicon-bot"
	userID := BotUserID
	botID := BotID
	if strings.HasPrefix(token, "xoxp-") {
		user = "test-user"
		userID = TestUserID
		botID = ""
	}
	writeOK(w, map[string]any{
		"ok": true, "url": "https://orchicon.example.slack.com/", "team": TeamName,
		"user": user, "team_id": TeamID, "user_id": userID, "bot_id": botID,
	})
}

func (s *Server) handleConnectionsOpen(w http.ResponseWriter, _ *http.Request, token string, _ url.Values, _ map[string]any) {
	if !strings.HasPrefix(token, "xapp-") {
		writeErr(w, "not_allowed_token_type")
		return
	}
	if code, ok := s.authErrFor(token); ok {
		writeErr(w, code)
		return
	}
	s.mu.Lock()
	s.connsN++
	wsURL := strings.Replace(s.srv.URL, "http://", "ws://", 1) + "/link/?ticket=" + fmt.Sprint(s.connsN)
	s.mu.Unlock()
	writeOK(w, map[string]any{
		"ok": true, "url": wsURL,
	})
}

func (s *Server) handleChatPost(w http.ResponseWriter, r *http.Request, token string, form url.Values, body map[string]any) {
	channel := form.Get("channel")
	text := form.Get("text")
	threadTS := form.Get("thread_ts")
	blocks := form.Get("blocks")
	if body != nil {
		if v, ok := body["channel"].(string); ok {
			channel = v
		}
		if v, ok := body["text"].(string); ok {
			text = v
		}
	}
	ts := s.nextTS()
	m := &Message{TS: ts, Text: text, ThreadTS: threadTS}
	if blocks != "" {
		m.Blocks = json.RawMessage(blocks)
	} else if body != nil {
		if b, err := json.Marshal(body["blocks"]); err == nil {
			m.Blocks = b
		}
	}
	isBot := strings.HasPrefix(token, "xoxb-")
	if isBot {
		m.BotID = BotID
	} else {
		m.User = TestUserID
	}
	s.store(channel, m)
	// Real-Slack side effects: a user post into a DM emits a message event; a bot post emits a
	// bot echo (which the connector must drop).
	if strings.HasPrefix(channel, "D") {
		if isBot {
			s.SendEnvelope("events_api", map[string]any{
				"type": "event_callback",
				"event": map[string]any{
					"type": "message", "channel_type": "im", "channel": channel,
					"bot_id": BotID, "text": text, "ts": ts,
				},
			})
		} else {
			s.SendEnvelope("events_api", map[string]any{
				"type": "event_callback",
				"event": map[string]any{
					"type": "message", "channel_type": "im", "channel": channel,
					"user": TestUserID, "text": text, "ts": ts,
				},
			})
		}
	}
	writeOK(w, map[string]any{"ok": true, "channel": channel, "ts": ts})
}

func (s *Server) handleChatUpdate(w http.ResponseWriter, _ *http.Request, _ string, form url.Values, _ map[string]any) {
	channel := form.Get("channel")
	ts := form.Get("ts")
	text := form.Get("text")
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.messages[channel] {
		if m.TS == ts {
			m.Text = text
			if b := form.Get("blocks"); b != "" {
				m.Blocks = json.RawMessage(b)
			}
			writeOK(w, map[string]any{"ok": true, "channel": channel, "ts": ts, "text": text})
			return
		}
	}
	writeErr(w, "message_not_found")
}

func (s *Server) handleConversationsOpen(w http.ResponseWriter, _ *http.Request, _ string, form url.Values, _ map[string]any) {
	users := form.Get("users")
	if users == "" {
		writeErr(w, "missing_argument")
		return
	}
	channel := "D" + users
	s.mu.Lock()
	if _, ok := s.messages[channel]; !ok {
		s.messages[channel] = nil
	}
	s.mu.Unlock()
	writeOK(w, map[string]any{
		"ok":      true,
		"channel": map[string]any{"id": channel, "is_im": true},
	})
}

func (s *Server) handleConversationsHistory(w http.ResponseWriter, _ *http.Request, _ string, form url.Values, _ map[string]any) {
	channel := form.Get("channel")
	oldest := form.Get("oldest")
	s.mu.Lock()
	defer s.mu.Unlock()
	msgs := s.messages[channel]
	out := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		if oldest != "" && m.TS <= oldest {
			continue
		}
		entry := map[string]any{"type": "message", "ts": m.TS, "text": m.Text, "bot_id": m.BotID, "user": m.User}
		if m.ThreadTS != "" {
			entry["thread_ts"] = m.ThreadTS
		}
		if len(m.Blocks) > 0 {
			entry["blocks"] = json.RawMessage(m.Blocks)
		}
		if len(m.Files) > 0 {
			files := make([]map[string]any, 0, len(m.Files))
			for _, f := range m.Files {
				files = append(files, map[string]any{
					"id": f.ID, "name": f.Name, "mimetype": f.MIME, "size": f.Size,
				})
			}
			entry["files"] = files
		}
		out = append(out, entry)
	}
	writeOK(w, map[string]any{"ok": true, "messages": out, "has_more": false})
}

func (s *Server) handleGetUploadURL(w http.ResponseWriter, _ *http.Request, _ string, form url.Values, _ map[string]any) {
	name := form.Get("filename")
	if name == "" {
		writeErr(w, "missing_argument")
		return
	}
	s.mu.Lock()
	s.seq++
	fileID := fmt.Sprintf("FUPLOAD%d", s.seq)
	s.pendingUp[fileID] = name
	s.mu.Unlock()
	writeOK(w, map[string]any{
		"ok":         true,
		"upload_url": s.srv.URL + "/upload/" + fileID,
		"file_id":    fileID,
	})
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	fileID := strings.TrimPrefix(r.URL.Path, "/upload/")
	data, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read failed", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	name := s.pendingUp[fileID]
	if name == "" {
		name = "upload.bin"
	}
	s.files[fileID] = &fileRec{name: name, mime: r.Header.Get("Content-Type"), data: data}
	s.mu.Unlock()
	writeOK(w, map[string]any{"ok": true})
}

func (s *Server) handleCompleteUpload(w http.ResponseWriter, _ *http.Request, token string, form url.Values, _ map[string]any) {
	// slack-go sends either channel_id (Channel) or channels (Channels, comma-separated); the
	// self-test's user-side upload uses Channels.
	channel := form.Get("channel_id")
	if channel == "" {
		if cs := form.Get("channels"); cs != "" {
			channel = strings.SplitN(cs, ",", 2)[0]
		}
	}
	isBot := strings.HasPrefix(token, "xoxb-")
	var files []struct {
		ID    string `json:"id"`
		Title string `json:"title"`
	}
	_ = json.Unmarshal([]byte(form.Get("files")), &files)
	s.mu.Lock()
	type emitted struct {
		id, name, mime, ts string
		size                int64
	}
	var share []emitted
	for _, f := range files {
		rec := s.files[f.ID]
		name := f.Title
		var mime string
		var data []byte
		if rec != nil {
			name = rec.name
			mime = rec.mime
			data = rec.data
		}
		s.uploads = append(s.uploads, CompletedUpload{ChatRef: channel, Name: name, MIME: mime, Data: data})
		// The uploaded file becomes visible in the channel history as a file message owned by the
		// uploader (a user upload is the user's, a bot upload the bot's — as on real Slack).
		if channel != "" {
			s.seq++
			ts := fmt.Sprintf("1700000000.%06d", s.seq)
			m := &Message{
				TS:    ts,
				Files: []FileMeta{{ID: f.ID, Name: name, MIME: mime, Size: int64(len(data))}},
			}
			if isBot {
				m.BotID = BotID
			} else {
				m.User = TestUserID
			}
			s.messages[channel] = append(s.messages[channel], m)
			if !isBot {
				share = append(share, emitted{id: f.ID, name: name, mime: mime, ts: ts, size: int64(len(data))})
			}
		}
	}
	s.mu.Unlock()
	// Real Slack emits a file_share message event for a user's upload; the connector's
	// EventFile path (and the self-test's image step) depends on it.
	if !isBot && channel != "" {
		for _, e := range share {
			fm := map[string]any{"id": e.id, "name": e.name, "mimetype": e.mime, "size": e.size}
			s.SendEnvelope("events_api", map[string]any{
				"type": "event_callback",
				"event": map[string]any{
					"type": "message", "channel_type": "im", "channel": channel,
					"user": TestUserID, "text": "", "ts": e.ts, "subtype": "file_share",
					"files": []map[string]any{fm},
					"message": map[string]any{
						"type": "message", "ts": e.ts,
						"files": []map[string]any{fm},
					},
				},
			})
		}
	}
	writeOK(w, map[string]any{"ok": true, "files": files})
}

func (s *Server) handleFilesInfo(w http.ResponseWriter, _ *http.Request, _ string, form url.Values, _ map[string]any) {
	fileID := form.Get("file")
	s.mu.Lock()
	rec := s.files[fileID]
	if rec == nil {
		s.mu.Unlock()
		writeErr(w, "file_not_found")
		return
	}
	info := map[string]any{
		"id":                   fileID,
		"name":                 rec.name,
		"mimetype":             rec.mime,
		"size":                 len(rec.data),
		"url_private_download": s.srv.URL + "/files-pri/" + fileID + "/" + url.PathEscape(rec.name),
	}
	s.mu.Unlock()
	writeOK(w, map[string]any{"ok": true, "file": info})
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !strings.HasPrefix(bearer, "xoxb-") {
		http.Error(w, "not authorized", http.StatusForbidden)
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/files-pri/"), "/", 2)
	if len(parts) != 2 {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	rec := s.files[parts[0]]
	s.mu.Unlock()
	if rec == nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if rec.mime != "" {
		w.Header().Set("Content-Type", rec.mime)
	}
	w.Write(rec.data)
}

// --- helpers -------------------------------------------------------------------

func (s *Server) store(channel string, m *Message) {
	s.mu.Lock()
	s.messages[channel] = append(s.messages[channel], m)
	s.mu.Unlock()
}

func (s *Server) nextTS() string {
	s.mu.Lock()
	s.seq++
	seq := s.seq
	s.mu.Unlock()
	return fmt.Sprintf("1700000000.%06d", seq)
}

func writeOK(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": code})
}
