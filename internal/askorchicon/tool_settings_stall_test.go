package askorchicon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestUpdateSettingsToolRejectsNegativeStallValues(t *testing.T) {
	cases := []struct {
		name string
		args string
	}{
		{"negative tool hang", `{"stall_tool_hang_seconds":-1}`},
		{"negative no progress", `{"stall_no_progress_window_seconds":-5}`},
		{"negative repetition count", `{"stall_repetition_count":-1}`},
		{"negative context editing", `{"context_editing_keep_tool_calls":-2}`},
		{"negative context editing trigger", `{"context_editing_trigger_tokens":-1}`},
		{"negative context editing floor", `{"context_editing_clear_at_least_tokens":-10}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := toolUpdateSettings(context.Background(), nil, json.RawMessage(c.args))
			if err == nil {
				t.Fatalf("toolUpdateSettings(%s) = nil error, want rejection", c.args)
			}
			if !strings.Contains(err.Error(), "must be blank") {
				t.Errorf("error = %q, want message naming blank/0 semantics", err.Error())
			}
		})
	}
}

func TestUpdateSettingsToolSchemaDocumentsTrueStallSemantics(t *testing.T) {
	reg := NewToolRegistry(nil, nil, nil)
	found, ok := reg.byName["update_settings"]
	if !ok {
		t.Fatal("update_settings tool definition not found")
	}
	hang := found.Properties["stall_tool_hang_seconds"].Description
	if !strings.Contains(hang, "0 = disabled") || !strings.Contains(hang, "900") {
		t.Errorf("stall_tool_hang_seconds description = %q, want '0 = disabled' and '900'", hang)
	}
	if strings.Contains(hang, "negative = disabled") || strings.Contains(hang, "0 = leave unchanged") {
		t.Errorf("stall_tool_hang_seconds description still has stale semantics: %q", hang)
	}
	if capDesc := found.Properties["max_tool_output_bytes"].Description; !strings.Contains(capDesc, "131072") {
		t.Errorf("max_tool_output_bytes description = %q, want 131072 default", capDesc)
	}
	if _, ok := found.Properties["clear_fields"]; !ok {
		t.Error("update_settings schema missing clear_fields property")
	}
	if _, ok := found.Properties["context_editing_keep_tool_calls"]; !ok {
		t.Error("update_settings schema missing context_editing_keep_tool_calls property")
	}
	for _, prop := range []string{
		"context_editing_trigger_tokens",
		"context_editing_clear_at_least_tokens",
		"context_editing_exclude_tools",
	} {
		if _, ok := found.Properties[prop]; !ok {
			t.Errorf("update_settings schema missing %s property", prop)
		}
	}
}
