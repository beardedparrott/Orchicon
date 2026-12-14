// channel_bridge_asks_test.go — the promoted-ask detection the messaging bridge's card source
// (OpenAsksForMessage) shares with the clients' card rendering.
package askorchicon

import (
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
)

func TestOpenAsksFromRow(t *testing.T) {
	row := db.MessageRow{
		ID: "msg_1", ConversationID: "conv_1",
		ToolCalls: []byte(`[
			{"id":"ask_open","function_name":"orchicon_ask_user","arguments":"{\"question\":\"Which colour?\",\"options\":[\"Red\",\"Green\"],\"allow_other\":true}"},
			{"id":"ask_wrapped","function_name":"mcp__orchicon__ask_user","arguments":"{\"question\":\"Wrapped?\",\"options\":[{\"label\":\"Yes\",\"description\":\"the affirmative\"},{\"label\":\"No\"}]}","issued_at_unix_ms":1},
			{"id":"ask_answered","function_name":"ask_user","arguments":"{\"question\":\"Old?\",\"options\":[\"a\",\"b\"]}"},
			{"id":"tool_1","function_name":"bash","arguments":"{\"cmd\":\"ls\"}"}
		]`),
		ToolResults: []byte(`[
			{"tool_call_id":"ask_open","output":"__orchicon_ask_awaiting_answer__"},
			{"tool_call_id":"ask_wrapped","output":""},
			{"tool_call_id":"ask_answered","output":"b"},
			{"tool_call_id":"tool_1","output":"ok"}
		]`),
	}
	asks, descs, err := openAsksFromRow(row, "conv_1")
	if err != nil {
		t.Fatalf("openAsksFromRow: %v", err)
	}
	if len(asks) != 2 {
		t.Fatalf("asks = %d, want 2 (the awaiting open ask + the wrapped awaiting ask): %+v", len(asks), asks)
	}
	byID := map[string]int{}
	for i, a := range asks {
		byID[a.AskId] = i
	}
	open, ok := byID["ask_open"]
	if !ok {
		t.Fatal("the awaiting ask_open is missing")
	}
	if asks[open].Question != "Which colour?" || !asks[open].AllowOther ||
		len(asks[open].Options) != 2 || asks[open].Options[0] != "Red" || asks[open].Options[1] != "Green" {
		t.Errorf("ask_open = %+v", asks[open])
	}
	if asks[open].ConversationId != "conv_1" {
		t.Errorf("ask_open conversation = %q, want conv_1", asks[open].ConversationId)
	}
	wrapped, ok := byID["ask_wrapped"]
	if !ok {
		t.Fatal("the wrapped awaiting ask is missing")
	}
	if len(descs[wrapped]) != 2 || descs[wrapped][0] != "the affirmative" || descs[wrapped][1] != "" {
		t.Errorf("ask_wrapped descs = %v, want [the affirmative, \"\"]", descs[wrapped])
	}
	for _, id := range []string{"ask_answered", "tool_1"} {
		if _, bad := byID[id]; bad {
			t.Errorf("%s must not be an open card (answered / not an ask)", id)
		}
	}
}

func TestOpenAsksFromRowNoResultMeansAwaiting(t *testing.T) {
	// A promoted ask recorded before the awaiting marker existed: no result at all.
	row := db.MessageRow{
		ID:          "msg_1",
		ToolCalls:   []byte(`[{"id":"old_ask","function_name":"mcp_orchicon_ask_user","arguments":"{\"question\":\"?\",\"options\":[\"x\",\"y\"]}"}]`),
		ToolResults: []byte(`[]`),
	}
	asks, _, err := openAsksFromRow(row, "conv_1")
	if err != nil {
		t.Fatalf("openAsksFromRow: %v", err)
	}
	if len(asks) != 1 || asks[0].AskId != "old_ask" {
		t.Fatalf("asks = %+v, want exactly old_ask", asks)
	}
}

func TestOpenAsksFromRowEmpty(t *testing.T) {
	asks, descs, err := openAsksFromRow(db.MessageRow{ToolCalls: []byte(`[]`), ToolResults: []byte(`[]`)}, "conv_1")
	if err != nil || len(asks) != 0 || len(descs) != 0 {
		t.Fatalf("empty row: asks=%+v descs=%v err=%v", asks, descs, err)
	}
	// A row with malformed ledger JSON is not a crash: no cards.
	asks, _, err = openAsksFromRow(db.MessageRow{ToolCalls: []byte(`{not json`), ToolResults: nil}, "conv_1")
	if err != nil || len(asks) != 0 {
		t.Fatalf("malformed row: asks=%+v err=%v", asks, err)
	}
}