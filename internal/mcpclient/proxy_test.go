package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestDedupeToolsListLine_DropsDuplicatesPreservesOrder(t *testing.T) {
	in := []byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"status","description":"first"},{"name":"list"},{"name":"status","description":"second"},{"name":"create"},{"name":"status","description":"third"}]}}` + "\n")
	var errBuf bytes.Buffer

	out := DedupeToolsListLine(in, &errBuf)
	if !bytes.HasSuffix(out, []byte("\n")) {
		t.Fatalf("expected trailing newline, got %q", out)
	}

	var parsed struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal output: %v", err)
	}
	if len(parsed.Result.Tools) != 3 {
		t.Fatalf("got %d tools, want 3: %+v", len(parsed.Result.Tools), parsed.Result.Tools)
	}
	if parsed.Result.Tools[0].Name != "status" || parsed.Result.Tools[0].Description != "first" {
		t.Errorf("first tool = %+v, want status (first)", parsed.Result.Tools[0])
	}
	if parsed.Result.Tools[1].Name != "list" || parsed.Result.Tools[2].Name != "create" {
		t.Errorf("unexpected tool order: %+v", parsed.Result.Tools)
	}
	if !strings.Contains(errBuf.String(), "dropped 2 duplicate") {
		t.Errorf("expected warning on stderr, got %q", errBuf.String())
	}
}

func TestDedupeToolsListLine_PassthroughWhenNoDuplicates(t *testing.T) {
	in := []byte(`{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"a"},{"name":"b"}]}}` + "\n")
	out := DedupeToolsListLine(in, nil)
	if !bytes.Equal(out, in) {
		t.Errorf("expected verbatim passthrough, got %q", out)
	}
}

func TestDedupeToolsListLine_PassthroughNonToolsResponse(t *testing.T) {
	in := []byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05"}}` + "\n")
	out := DedupeToolsListLine(in, nil)
	if !bytes.Equal(out, in) {
		t.Errorf("expected verbatim passthrough, got %q", out)
	}
}

func TestRunStdioDedupeProxy_EmptyCommand(t *testing.T) {
	err := RunStdioDedupeProxy(context.Background(), nil, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil {
		t.Fatal("expected error for empty command")
	}
}
