package slacktest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// --- Socket Mode websocket ------------------------------------------------------

// handleSocket upgrades the connection, sends `hello`, flushes queued envelopes, and records
// acks. The read loop consumes whatever the client sends (acks) into the ack recorder.
func (s *Server) handleSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.wsDials++
	c := &wsConn{conn: conn, send: make(chan []byte, 64), done: make(chan struct{})}
	s.conns[c] = true
	queued := s.queued
	s.queued = nil
	for _, q := range queued {
		if m, ok := q.(map[string]any); ok {
			if eid, _ := m["envelope_id"].(string); eid != "" {
				s.delivered[eid] = true
			}
		}
	}
	s.mu.Unlock()

	// hello, then everything the test queued before the first connection.
	s.writeToConn(c, map[string]any{
		"type":            "hello",
		"num_connections": 1,
		"connection_info": map[string]any{"app_id": AppID},
	})
	for _, env := range queued {
		s.writeToConn(c, env)
	}

	// Writer goroutine.
	go func() {
		for msg := range c.send {
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				return
			}
		}
		conn.Close()
	}()

	// Reader goroutine: records acks, exits when the connection closes.
	go func() {
		defer func() {
			s.mu.Lock()
			delete(s.conns, c)
			s.mu.Unlock()
			close(c.done)
			conn.Close()
		}()
		for {
			_, msg, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var resp struct {
				EnvelopeID string          `json:"envelope_id"`
				Payload    json.RawMessage `json:"payload"`
			}
			if err := json.Unmarshal(msg, &resp); err != nil {
				continue
			}
			s.recordAck(Ack{EnvelopeID: resp.EnvelopeID, Payload: resp.Payload, At: time.Now()})
		}
	}()
}

func (s *Server) writeToConn(c *wsConn, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	select {
	case c.send <- b:
	case <-c.done:
	}
}

func (s *Server) recordAck(a Ack) {
	s.mu.Lock()
	s.acks = append(s.acks, a)
	cond := s.acksCond
	s.acksCond = make(chan struct{})
	s.mu.Unlock()
	close(cond)
}

// Acks returns every recorded ack, in order.
func (s *Server) Acks() []Ack {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Ack(nil), s.acks...)
}

// Unacked returns the envelope ids that were sent but never acked.
func (s *Server) Unacked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	acked := map[string]bool{}
	for _, a := range s.acks {
		acked[a.EnvelopeID] = true
	}
	out := []string{}
	for id := range s.sentEnvs {
		// Only envelopes actually written to a live socket count as "owed an ack";
		// ones queued for a socket that never came are not the connector's fault.
		if !s.delivered[id] {
			continue
		}
		if !acked[id] {
			out = append(out, id)
		}
	}
	return out
}

// WaitAck blocks up to timeout for an ack with the given envelope id.
func (s *Server) WaitAck(timeout time.Duration, envelopeID string) (Ack, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		for _, a := range s.acks {
			if a.EnvelopeID == envelopeID {
				s.mu.Unlock()
				return a, true
			}
		}
		cond := s.acksCond
		s.mu.Unlock()
		select {
		case <-cond:
		case <-time.After(50 * time.Millisecond):
		}
	}
	return Ack{}, false
}

// SendEnvelope injects a Socket Mode envelope of the given type ("events_api",
// "slash_commands", "interactive", "disconnect") and returns its envelope id. Envelopes sent
// before the first connection are queued and flushed right after `hello`.
func (s *Server) SendEnvelope(typ string, payload any) string {
	s.mu.Lock()
	s.seq++
	envID := fmt.Sprintf("env-%d", s.seq)
	env := map[string]any{
		"type":        typ,
		"envelope_id": envID,
	}
	if typ != "disconnect" {
		env["payload"] = payload
		env["accepts_response_payload"] = true
	}
	sent := time.Now()
	s.sentEnvs[envID] = sent
	var live []*wsConn
	for c := range s.conns {
		live = append(live, c)
	}
	if len(live) == 0 {
		s.queued = append(s.queued, env)
		s.mu.Unlock()
		// Wait for a connection to come up and flush the queue, then settle the ack so the
		// caller never races the fake's reader at teardown.
		s.waitLiveConn(2 * time.Second)
		s.settleAck(envID, 800*time.Millisecond)
		return envID
	}
	s.delivered[envID] = true
	s.mu.Unlock()
	for _, c := range live {
		s.writeToConn(c, env)
	}
	s.settleAck(envID, 800*time.Millisecond)
	return envID
}

// settleAck blocks briefly until the connector has acked envID. Acks are sent before dispatch,
// so by the time an injected event reaches the Sink the ack is already on the wire; this just
// gives the fake's reader the moment to record it, making post-run ack sweeps deterministic.
func (s *Server) settleAck(envID string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		found := false
		for _, a := range s.acks {
			if a.EnvelopeID == envID {
				found = true
				break
			}
		}
		cond := s.acksCond
		s.mu.Unlock()
		if found {
			return
		}
		select {
		case <-cond:
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// waitLiveConn blocks until at least one websocket connection exists or timeout elapses.
func (s *Server) waitLiveConn(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		n := len(s.conns)
		s.mu.Unlock()
		if n > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// SendDisconnect sends a disconnect envelope and drops the connection after 50 ms, the way
// Slack's refresh_requested flow behaves.
func (s *Server) SendDisconnect(reason string) {
	s.mu.Lock()
	s.seq++
	envID := fmt.Sprintf("env-%d", s.seq)
	s.sentEnvs[envID] = time.Now()
	env := map[string]any{"type": "disconnect", "reason": reason, "envelope_id": envID}
	live := make([]*wsConn, 0, len(s.conns))
	for c := range s.conns {
		live = append(live, c)
	}
	if len(live) == 0 {
		s.queued = append(s.queued, env)
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	for _, c := range live {
		s.writeToConn(c, env)
		go func(c *wsConn) {
			time.Sleep(50 * time.Millisecond)
			c.conn.Close()
		}(c)
	}
}

// --- convenience injectors ------------------------------------------------------

// InjectIM injects a `message` event from a user into an IM channel.
func (s *Server) InjectIM(user, channel, text, ts string) string {
	return s.SendEnvelope("events_api", map[string]any{
		"type": "event_callback",
		"event": map[string]any{
			"type": "message", "channel_type": "im", "channel": channel,
			"user": user, "text": text, "ts": ts,
		},
	})
}

// InjectChannelMessage injects a `message` event in a non-IM channel (dropped at the source).
func (s *Server) InjectChannelMessage(channelType, channel, text, ts string) string {
	return s.SendEnvelope("events_api", map[string]any{
		"type": "event_callback",
		"event": map[string]any{
			"type": "message", "channel_type": channelType, "channel": channel,
			"user": "U1", "text": text, "ts": ts,
		},
	})
}

// InjectFileShare injects a file_share message event into an IM.
func (s *Server) InjectFileShare(user, channel, fileID string) string {
	return s.SendEnvelope("events_api", map[string]any{
		"type": "event_callback",
		"event": map[string]any{
			"type": "message", "channel_type": "im", "channel": channel,
			"user": user, "text": "", "ts": "1700000000.000001", "subtype": "file_share",
			"files": []map[string]any{{"id": fileID, "name": "img.png", "mimetype": "image/png", "size": 3}},
			"message": map[string]any{
				"type": "message", "ts": "1700000000.000001",
				"files": []map[string]any{{"id": fileID, "name": "img.png", "mimetype": "image/png", "size": 3}},
			},
		},
	})
}

// InjectSlash injects a slash_commands envelope.
func (s *Server) InjectSlash(user, channel, command, text string) string {
	return s.SendEnvelope("slash_commands", map[string]any{
		"type": "slash_command", "user_id": user, "user_name": "testuser",
		"channel_id": channel, "command": "/" + strings.TrimPrefix(command, "/"),
		"text": text, "trigger_id": "T-" + command,
	})
}

// InjectBlockAction injects a block_actions interaction with one button.
func (s *Server) InjectBlockAction(user, channel, actionID, value, msgTS string) string {
	return s.SendEnvelope("interactive", map[string]any{
		"type":       "block_actions",
		"user":       map[string]any{"id": user},
		"channel":    map[string]any{"id": channel},
		"message_ts": msgTS,
		"message":    map[string]any{"ts": msgTS, "thread_ts": msgTS},
		"actions": []map[string]any{{
			// "block_id" is REQUIRED: slack-go's ActionCallbacks.UnmarshalJSON routes actions
			// to BlockActions only when the action carries a block_id field.
			"type": "button", "action_id": actionID, "action_ts": "1700000001.000001",
			"block_id": "orchicon_block", "value": value,
		}},
	})
}

// InjectSuggestion injects a block_suggestion interaction (external-select typeahead).
func (s *Server) InjectSuggestion(user, actionID, value string) string {
	return s.SendEnvelope("interactive", map[string]any{
		"type":      "block_suggestion",
		"user":      map[string]any{"id": user},
		"channel":   map[string]any{"id": "D" + user},
		"action_id": actionID, "value": value,
	})
}

// PutFile stores a file as if it had been uploaded, and returns its id. The fake serves it at
// url_private_download for the bot token.
func (s *Server) PutFile(name, mime string, data []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	fileID := fmt.Sprintf("FFILE%d", s.seq)
	s.files[fileID] = &fileRec{name: name, mime: mime, data: data}
	return fileID
}

// DownloadURL returns the fake's private download URL for a file.
func (s *Server) DownloadURL(fileID string) string {
	s.mu.Lock()
	rec := s.files[fileID]
	s.mu.Unlock()
	if rec == nil {
		return ""
	}
	return s.srv.URL + "/files-pri/" + fileID + "/" + rec.name
}

// Uploads returns the completed uploads recorded by the fake.
func (s *Server) Uploads() []CompletedUpload {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]CompletedUpload(nil), s.uploads...)
}

// WaitConns blocks until at least one websocket connection exists (up to timeout).
func (s *Server) WaitConns(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		n := len(s.conns)
		s.mu.Unlock()
		if n > 0 {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
