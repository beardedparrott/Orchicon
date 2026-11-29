package e2e

import (
	"fmt"
	"strings"
	"testing"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
)

func TestPlanEpicCoversFourAdaptersInBothModes(t *testing.T) {
	if got := len(planEpic.tasks); got < 8 {
		t.Fatalf("planEpic has %d tasks, want at least 8 (4 adapters x 2 execution modes)", got)
	}
	for i, task := range planEpic.tasks {
		if strings.TrimSpace(task.title) == "" {
			t.Errorf("task %d has empty title", i+1)
		}
		if len(task.ac) == 0 {
			t.Errorf("task %d (%q) has no acceptance criteria", i+1, task.title)
		}
	}
}

func TestOptsAdaptersIncludesAllFourInOrder(t *testing.T) {
	c := opts{
		orchiconRef:    "orchicon/deepseek/deepseek-v4-flash",
		claudeRef:      "claude/anthropic/claude-sonnet-4",
		antigravityRef: "antigravity/google/gemini-4-hydrogen-low",
		opencodeRef:    "opencode/deepseek/deepseek-v4-flash",
	}
	got := adapterNames(c.adapters())
	want := []string{"orchicon", "claude", "antigravity", "opencode"}
	if len(got) != len(want) {
		t.Fatalf("adapters = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("adapters[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestAssignMatrixSlotsCoversAllFourAdaptersLocalAndRuntime(t *testing.T) {
	tasks := make([]workItem, len(planEpic.tasks))
	for i, pt := range planEpic.tasks {
		tasks[i] = workItem{id: fmt.Sprintf("wi-%d", i+1), title: pt.title}
	}
	adapters := []adapter{
		{kind: "orchicon", ref: "orchicon/deepseek/deepseek-v4-flash"},
		{kind: "claude", ref: "claude/anthropic/claude-sonnet-4"},
		{kind: "antigravity", ref: "antigravity/google/gemini-4-hydrogen-low"},
		{kind: "opencode", ref: "opencode/deepseek/deepseek-v4-flash"},
	}

	slots := assignMatrixSlots(tasks, adapters, false)
	if len(slots) != len(tasks) {
		t.Fatalf("slots = %d, want %d", len(slots), len(tasks))
	}

	seen := map[string]map[apiv1.ExecutionMode]int{}
	for _, s := range slots {
		if seen[s.adapter.kind] == nil {
			seen[s.adapter.kind] = map[apiv1.ExecutionMode]int{}
		}
		seen[s.adapter.kind][s.mode]++
	}
	for _, a := range adapters {
		if seen[a.kind][apiv1.ExecutionMode_EXECUTION_MODE_LOCAL] == 0 {
			t.Errorf("adapter %q got 0 local slots in 4-adapter matrix (seen=%v)", a.kind, seen)
		}
		if seen[a.kind][apiv1.ExecutionMode_EXECUTION_MODE_RUNTIME] == 0 {
			t.Errorf("adapter %q got 0 runtime slots in 4-adapter matrix (seen=%v)", a.kind, seen)
		}
	}
}

func TestAssignMatrixSlotsLocalOnlyCoversAllFourEvenOnSixTasks(t *testing.T) {
	tasks := make([]workItem, 6)
	for i := range tasks {
		tasks[i] = workItem{id: fmt.Sprintf("wi-%d", i+1), title: fmt.Sprintf("Task %d", i+1)}
	}
	adapters := []adapter{
		{kind: "orchicon", ref: "orchicon/deepseek/deepseek-v4-flash"},
		{kind: "claude", ref: "claude/anthropic/claude-sonnet-4"},
		{kind: "antigravity", ref: "antigravity/google/gemini-4-hydrogen-low"},
		{kind: "opencode", ref: "opencode/deepseek/deepseek-v4-flash"},
	}

	slots := assignMatrixSlots(tasks, adapters, true)
	seen := map[string]int{}
	for _, s := range slots {
		if s.mode != apiv1.ExecutionMode_EXECUTION_MODE_LOCAL {
			t.Errorf("slot %d got mode %v under -local-only", s.index, s.mode)
		}
		seen[s.adapter.kind]++
	}
	for _, a := range adapters {
		if seen[a.kind] == 0 {
			t.Errorf("adapter %q starved under -local-only on 6-task project (seen=%v)", a.kind, seen)
		}
	}
}
