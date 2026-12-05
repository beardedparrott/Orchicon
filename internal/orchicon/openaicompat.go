package orchicon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/beardedparrott/orchicon/internal/scheduler"
)

// OpenAICompatClient is the native Chat Completions wire client (D4): SSE streaming, tool_calls
// fragment accumulation, usage incl.
type OpenAICompatClient struct {
	BaseURL string // e.g. https://api.openai.com/v1 (chat path appends /chat/completions)
	APIKey  string
	Quirks  Quirks

	// AuthStyle "bearer" (default) or "none". ExtraHeaders ride requests.
	AuthStyle    string
	ExtraHeaders map[string]string

	// SessionID is the stable per-conversation/per-execution id sent as
	// `x-opencode-session` (OpenCode Zen/Go D1). Empty = no header.
	SessionID string

	// Route selects the wire endpoint.
	Route string

	HTTP  *http.Client
	Retry RetryPolicy
	// Logf, when set, reports repair and retry decisions. Nil = silent (tests, and any caller that has no
	// logger to hand).
	Logf func(format string, args ...any)

	// ModelsFn supplies ListModels (registry wires the sourcing service).
	ModelsFn func(ctx context.Context) ([]ModelInfo, error)

	// ProviderID labels errors/logs ("openai", tenant custom slug, ...).
	ProviderID string
}

// Capabilities reports the compat feature surface (quirk-shaped).
func (c *OpenAICompatClient) Capabilities() Capabilities {
	return Capabilities{
		Streaming: true, Tools: c.Quirks.SupportsToolCalls,
		ReasoningEfforts: c.Quirks.SupportsReasoningEffort, ImageInput: true,
	}
}

// ListModels resolves through the sourcing service.
func (c *OpenAICompatClient) ListModels(ctx context.Context) ([]ModelInfo, error) {
	if c.ModelsFn != nil {
		return c.ModelsFn(ctx)
	}
	return nil, fmt.Errorf("%s: model sourcing not wired for this client", c.ProviderID)
}

// --- request wire types -----------------------------------------------------

type oaToolCall struct {
	Index    int    `json:"index,omitempty"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}

// oaMsgMarshal carries the OpenAI message wire shape.
type oaMsg struct {
	Role       string       `json:"role"`
	Content    any          `json:"content,omitempty"`
	ToolCalls  []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID string       `json:"tool_call_id,omitempty"`
	Name       string       `json:"name,omitempty"`
	// It is emitted ONLY when the provider's quirks ask for it (ReplayReasoning).
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

type oaRequest struct {
	Model           string           `json:"model"`
	Messages        []oaMsg          `json:"messages"`
	Tools           []oaToolDef      `json:"tools,omitempty"`
	Stream          bool             `json:"stream"`
	StreamOptions   *oaStreamOptions `json:"stream_options,omitempty"`
	MaxTokens       int64            `json:"max_tokens,omitempty"`
	Temperature     *float64         `json:"temperature,omitempty"`
	ReasoningEffort string           `json:"reasoning_effort,omitempty"`
	Reasoning       string           `json:"reasoning,omitempty"`
}

// oaPart is one element of a multimodal OpenAI-compat content array. It used to be declared inside the
// user-image branch of buildOpenAIRequest; it is now package-level so the user-image path and the
// tool-result-image path share ONE shape (and so the URL is a named type rather than an anonymous struct
// inlined twice).
type oaPart struct {
	Type     string      `json:"type"`
	Text     string      `json:"text,omitempty"`
	ImageURL *oaImageURL `json:"image_url,omitempty"`
}

// oaImageURL is the image_url element of an oaPart.
type oaImageURL struct {
	URL string `json:"url"`
}

// imageDataURL renders raw bytes as the data: URL the OpenAI-compat image_url part expects.
func imageDataURL(mime string, data []byte) string {
	if mime == "" {
		mime = "image/png"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

type oaStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type oaToolDef struct {
	Type     string `json:"type"` // function
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
	} `json:"function"`
}

// buildOpenAIRequest shapes the compat request per quirks (D4).
const repairAttempts = 2

// buildOpenAIRequestWithReplay is buildOpenAIRequest with the reasoning replay forced on.
func buildOpenAIRequestWithReplay(req TurnRequest, q Quirks, forceReplay bool) oaRequest {
	if forceReplay {
		q.ReplayReasoning = true
	}
	return buildOpenAIRequest(req, q)
}

func buildOpenAIRequest(req TurnRequest, q Quirks) oaRequest {
	or := oaRequest{
		Model: req.Model, Stream: true,
		MaxTokens: req.MaxTokens, Temperature: req.Temperature,
	}
	if q.StreamOptionsIncludeUsage {
		or.StreamOptions = &oaStreamOptions{IncludeUsage: true}
	}
	if req.ReasoningEffort != "" && q.SupportsReasoningEffort {
		field := q.ReasoningField
		if field == "" {
			field = "reasoning_effort"
		}
		if field == "reasoning" {
			or.Reasoning = req.ReasoningEffort
		} else {
			or.ReasoningEffort = req.ReasoningEffort
		}
	}
	if q.SupportsToolCalls && len(req.Tools) > 0 {
		for _, t := range req.Tools {
			var td oaToolDef
			td.Type = "function"
			td.Function.Name = t.Name
			td.Function.Description = t.Description
			if t.ParamsJSON != "" {
				td.Function.Parameters = json.RawMessage(t.ParamsJSON)
			}
			or.Tools = append(or.Tools, td)
		}
	}

	// Messages: system handling (developer role / merge-into-user), then history. ASSISTANT REASONING
	// IS REPLAYED WHEN THE PROVIDER REQUIRES IT.
	sysRole := "system"
	if q.SupportsDeveloperRole {
		sysRole = "developer"
	}
	sysText := systemText(req.System)
	if sysText != "" && !q.MergeSystemIntoUser {
		or.Messages = append(or.Messages, oaMsg{Role: sysRole, Content: sysText})
	}
	for _, m := range req.Messages {
		switch m.Role {
		case RoleTool:
			var imgs []oaPart
			for _, c := range m.Content {
				if c.ToolResult == nil {
					continue
				}
				or.Messages = append(or.Messages, oaMsg{
					Role: "tool", ToolCallID: c.ToolResult.ToolCallID,
					Content: c.ToolResult.Content, Name: toolNameForID(req, c.ToolResult.ToolCallID),
				})
				for _, img := range c.ToolResult.Images {
					if len(img.Data) == 0 || !scheduler.IsImageMIME(img.MimeType) {
						continue
					}
					imgs = append(imgs, oaPart{Type: "image_url", ImageURL: &oaImageURL{URL: imageDataURL(img.MimeType, img.Data)}})
				}
			}
			if len(imgs) > 0 {
				// A `tool` message's content is a bare STRING, so an image cannot ride it. Anthropic expresses
				// a tool image as a tool_result content array; the OpenAI-compat schema has no such thing, so
				// the images go in ONE synthetic user message AFTER the tool results — the documented way to
				// feed a tool's image back to a vision model. The `[image: name]` placeholder left in the tool
				// result text is what ties a picture to the call that produced it.
				//
				// No capability gate here: OpenAICompatClient.Capabilities reports ImageInput:true (as does
				// the Anthropic client) and buildOpenAIRequest receives no capability input. A profile that
				// truly cannot take images must thread that through Quirks before this line grows a condition.
				header := oaPart{Type: "text", Text: "Images returned by the tool call(s) above:"}
				or.Messages = append(or.Messages, oaMsg{Role: "user", Content: append([]oaPart{header}, imgs...)})
			}
		case RoleAssistant:
			om := oaMsg{Role: "assistant"}
			var text strings.Builder
			for _, c := range m.Content {
				switch {
				case c.Text != nil:
					text.WriteString(*c.Text)
				case c.ToolUse != nil:
					tc := oaToolCall{ID: c.ToolUse.ToolCallID, Type: "function"}
					tc.Function.Name = c.ToolUse.Name
					tc.Function.Arguments = c.ToolUse.ArgsJSON
					om.ToolCalls = append(om.ToolCalls, tc)
				}
				// The message's reasoning rides whichever content block carried it. Attached AFTER the text
				// and tool calls are collected, because it belongs to the MESSAGE, not to one block.
				if q.ReplayReasoning && c.Reasoning != nil && *c.Reasoning != "" {
					om.ReasoningContent = *c.Reasoning
				}
			}
			if text.Len() > 0 {
				om.Content = text.String()
			}
			or.Messages = append(or.Messages, om)
		default: // user
			hasImage := false
			for _, c := range m.Content {
				if c.Image != nil {
					hasImage = true
				}
			}
			if hasImage {
				parts := []oaPart{}
				for _, c := range m.Content {
					switch {
					case c.Text != nil:
						parts = append(parts, oaPart{Type: "text", Text: *c.Text})
					case c.Image != nil:
						parts = append(parts, oaPart{Type: "image_url", ImageURL: &oaImageURL{URL: *c.Image}})
					}
				}
				or.Messages = append(or.Messages, oaMsg{Role: "user", Content: parts})
			} else {
				var text strings.Builder
				for _, c := range m.Content {
					if c.Text != nil {
						text.WriteString(*c.Text)
					}
				}
				if sysText != "" && q.MergeSystemIntoUser && len(or.Messages) == 0 {
					text.WriteString(sysText + "\n\n")
				}
				or.Messages = append(or.Messages, oaMsg{Role: "user", Content: text.String()})
			}
		}
	}
	return or
}

func systemText(blocks []SystemBlock) string {
	var b strings.Builder
	for i, s := range blocks {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(s.Text)
	}
	return b.String()
}

func toolNameForID(req TurnRequest, id string) string {
	for _, m := range req.Messages {
		for _, c := range m.Content {
			if c.ToolUse != nil && c.ToolUse.ToolCallID == id {
				return c.ToolUse.Name
			}
		}
	}
	return ""
}

// --- stream -------------------------------------------------------------------

// StreamTurn streams one turn. Pre-stream failures retry (408/409/429/5xx,
// connection); the trailing usage-only chunk is drained before Finish.
func (c *OpenAICompatClient) StreamTurn(ctx context.Context, req TurnRequest) (TurnStream, error) {
	// The Responses wire has a different request/response shape — delegate to the dedicated client when
	// Route selects it (OpenCode Zen/Go responses-route models).
	if c.Route == "responses" {
		rc := &ResponsesClient{
			BaseURL: c.BaseURL, APIKey: c.APIKey, HTTP: c.HTTP, Retry: c.Retry,
			ProviderID: c.ProviderID, ModelsFn: c.ModelsFn,
		}
		return rc.StreamTurn(ctx, req)
	}
	// The body is marshalled INSIDE the send loop below, not here: a repair mutates the request, so the bytes
	// must be re-derived per attempt or a repaired request would be sent with the stale body.
	var err error
	httpc := c.HTTP
	if httpc == nil {
		httpc = http.DefaultClient
	}
	url := strings.TrimRight(c.BaseURL, "/") + "/" + c.wirePath()

	// THE SEND LOOP HANDLES TWO KINDS OF FAILURE, and the distinction is the point:
	quirkReplayReasoning := ReplayReasoningLearned(c.replayKey())
	repairs := 0
	resp, serr := sendWithRepair(ctx, c.Retry, c.Logf,
		func(ctx context.Context, b []byte) (*http.Response, error) {
			return postJSON(ctx, httpc, url, c.requestHeaders(req.SessionID), b)
		},
		func() ([]byte, error) {
			return json.Marshal(buildOpenAIRequestWithReplay(req, c.Quirks, quirkReplayReasoning))
		},
		&req,
		func(kind RepairKind) bool {
			switch kind {
			case RepairReasoningContent:
				// The provider demands reasoning back.
				if repairRequest(RepairReasoningContent, &req) {
					quirkReplayReasoning = true
					// …and REMEMBER it.
					if noteReplayReasoningDemanded(c.replayKey()) {
						c.logf("%s requires reasoning replay (reasoning_content) — replaying it from now on: %v", c.label(), kind)
					}
					repairs++
					return true
				}
				return false
			default:
				if repairRequest(kind, &req) {
					repairs++
					return true
				}
				return false
			}
		})
	err = serr
	if err != nil {
		// A reasoning_content rejection that survived the repair budget is the one failure whose cause is
		// invisible in the provider's text: say what the final request actually carried.
		if k, _ := statusErrRepairable(err); k == RepairReasoningContent {
			err = fmt.Errorf("%w (%s)", err, reasoningReplayReport(req, quirkReplayReasoning, repairs))
		}
		return nil, err
	}
	return newOpenAIStream(resp.Body), nil
}

// replayKey identifies the endpoint for the learned-replay set: the provider id when the client has one (the
// registry always sets it), the base URL otherwise (a client built directly, as tests do).
func (c *OpenAICompatClient) replayKey() string {
	if c.ProviderID != "" {
		return c.ProviderID
	}
	return c.BaseURL
}

// logf reports a repair/retry decision. A no-op unless the client was given a logger: the adapter's other
// paths log through slog, and this one must not force a logger into every test that builds a client.
func (c *OpenAICompatClient) logf(format string, args ...any) {
	if c.Logf != nil {
		c.Logf(format, args...)
	}
}

func (c *OpenAICompatClient) label() string {
	if c.ProviderID != "" {
		return c.ProviderID
	}
	return "openai-compat"
}

// wirePath returns the endpoint path for the selected Route.
func (c *OpenAICompatClient) wirePath() string {
	switch c.Route {
	case "responses":
		return "responses"
	case "messages":
		return "messages"
	default:
		return "chat/completions"
	}
}

func (c *OpenAICompatClient) requestHeaders(sessionID string) map[string]string {
	h := map[string]string{
		"content-type": "application/json",
		"accept":       "text/event-stream",
		// First-party user-agent: OpenCode Zen/Go reject generic SDK/HTTP
		// library names (https://opencode.ai/docs/go/#where-can-i-use-it).
		"user-agent": userAgent(),
	}
	switch c.AuthStyle {
	case "none":
	case "bearer":
		fallthrough
	default:
		if c.APIKey != "" {
			h["authorization"] = "Bearer " + c.APIKey
		}
	}
	// Stable per-conversation/per-execution session id (OpenCode D1).
	if sessionID != "" {
		h["x-opencode-session"] = sessionID
	}
	for k, v := range c.ExtraHeaders {
		h[strings.ToLower(k)] = v
	}
	return h
}

// --- chunk decoding -------------------------------------------------------------

type oaChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			Reasoning        string `json:"reasoning"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason any `json:"finish_reason"`
	} `json:"choices"`
	Usage *oaUsage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

type oaUsage struct {
	PromptTokens        int64 `json:"prompt_tokens"`
	CompletionTokens    int64 `json:"completion_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

// oaNoCache derives the fresh (uncached) input-token figure from an OpenAI-compatible usage block:
// prompt_tokens is cache-INCLUSIVE, so fresh = max(0, prompt − cached).
func oaNoCache(total, cached int64) int64 {
	if d := total - cached; d > 0 {
		return d
	}
	return 0
}

type openaiStream struct {
	r    *sseReader
	body io.Closer

	usage    Usage
	stop     StopReason
	haveStop bool
	drained  bool

	tools   map[int]*oaToolAcc
	toolOrd []int
	queue   []Event // ordered event backlog (Start → Delta → … → Finish)

	// think splits llama.cpp-style INLINE reasoning (the "think" tag pair in delta.content) into
	// ReasoningDelta events (thinksplit.go).
	think *thinkSplitter
}

type oaToolAcc struct {
	ID   string
	Name string
	Args strings.Builder
	Done bool
}

func newOpenAIStream(body io.ReadCloser) *openaiStream {
	return &openaiStream{r: newSSEReader(body), body: body, tools: map[int]*oaToolAcc{}, think: newThinkSplitter()}
}

func (s *openaiStream) Close() error {
	if rc, ok := s.body.(io.Closer); ok {
		return rc.Close()
	}
	return nil
}

// Next yields normalized events.
func (s *openaiStream) Next(ctx context.Context) (Event, bool, error) {
	_ = ctx
	for {
		if ev := s.pop(); ev != nil {
			return ev, true, nil
		}
		if s.drained {
			return nil, false, nil
		}
		frame, ok, err := s.r.Next()
		if err != nil {
			return s.fail(fmt.Errorf("openai-compat: stream read: %w", err))
		}
		if !ok || frame.Done() {
			s.flush()
			continue
		}
		if frame.Data == "" {
			continue
		}
		var ch oaChunk
		if err := json.Unmarshal([]byte(frame.Data), &ch); err != nil {
			return s.fail(fmt.Errorf("openai-compat: bad chunk: %w", err))
		}
		if ch.Error != nil {
			return s.fail(fmt.Errorf("openai-compat: provider error: %s", ch.Error.Message))
		}
		// Usage arrives on the trailing usage-only chunk (choices empty) or
		// the final content chunk — record whenever present (last wins).
		if ch.Usage != nil {
			// Normalize InputTokens to the FRESH bucket (QA bug A): OpenAI-compat prompt_tokens is
			// cache-INCLUSIVE — it already counts prompt_tokens_details.cached_tokens.
			cached := int64(0)
			if ch.Usage.PromptTokensDetails != nil {
				cached = ch.Usage.PromptTokensDetails.CachedTokens
			}
			s.usage.InputTokens = oaNoCache(ch.Usage.PromptTokens, cached)
			s.usage.OutputTokens = ch.Usage.CompletionTokens
			s.usage.CacheReadTokens = cached
		}
		for _, choice := range ch.Choices {
			d := choice.Delta
			if d.Content != "" {
				// Inline-reasoning routing: the "think" tag pair inside content becomes ReasoningDelta (llama.cpp
				// default), everything else passes through as content.
				s.think.feed(d.Content, &s.queue)
			}
			switch {
			case d.ReasoningContent != "":
				s.queue = append(s.queue, ReasoningDelta{Text: d.ReasoningContent})
			case d.Reasoning != "":
				s.queue = append(s.queue, ReasoningDelta{Text: d.Reasoning})
			}
			for _, tc := range d.ToolCalls {
				acc := s.tools[tc.Index]
				isNew := acc == nil
				if isNew {
					acc = &oaToolAcc{}
					s.tools[tc.Index] = acc
					s.toolOrd = append(s.toolOrd, tc.Index)
				}
				if tc.ID != "" {
					acc.ID = tc.ID
				}
				if tc.Function.Name != "" {
					acc.Name = tc.Function.Name
				}
				if isNew {
					s.queue = append(s.queue, ToolCallStart{Index: tc.Index, ToolCallID: acc.ID, Name: acc.Name})
				}
				if tc.Function.Arguments != "" {
					acc.Args.WriteString(tc.Function.Arguments)
					s.queue = append(s.queue, ToolCallDelta{Index: tc.Index, ArgsJSONDelta: tc.Function.Arguments})
				}
			}
			if choice.FinishReason != nil {
				if fr, isStr := choice.FinishReason.(string); isStr && fr != "" {
					s.stop = mapOpenAIStop(fr)
					s.haveStop = true
					// NOTE: Finish is NOT emitted here — a trailing
					// usage-only chunk may still follow. Drain continues.
				}
			}
		}
	}
}

// pop hands back one queued event (nil when empty).
func (s *openaiStream) pop() Event {
	if len(s.queue) == 0 {
		return nil
	}
	ev := s.queue[0]
	s.queue = s.queue[1:]
	return ev
}

// flush emits accumulated complete tool calls (in first-appearance order), then the held Finish.
func (s *openaiStream) flush() {
	s.think.drain(&s.queue)
	for _, idx := range s.toolOrd {
		acc := s.tools[idx]
		args := acc.Args.String()
		if args == "" || !json.Valid([]byte(args)) {
			args = "{}" // flush-on-drain: never emit unparseable args silently
		}
		s.queue = append(s.queue, ToolCall{Index: idx, ToolCallID: acc.ID, Name: acc.Name, ArgsJSON: args})
	}
	s.toolOrd = nil
	s.drained = true
	if !s.haveStop {
		// NO provider stop reason: the stream ended without delivering an end-of-response signal (a
		// truncated/aborted generation, not a completed turn).
		s.stop = StopOther
	}
	s.queue = append(s.queue, Finish{StopReason: s.stop, Usage: s.usage})
}

func (s *openaiStream) fail(err error) (Event, bool, error) {
	s.drained = true
	return StreamError{Err: err}, true, err
}

func mapOpenAIStop(reason string) StopReason {
	switch reason {
	case "stop":
		return StopStop
	case "length":
		return StopLength
	case "tool_calls", "function_call":
		return StopToolUse
	case "content_filter":
		return StopContentFilter
	default:
		return StopOther
	}
}
