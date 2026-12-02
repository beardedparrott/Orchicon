package scheduler

import (
	"context"
	"testing"

	"github.com/beardedparrott/orchicon/internal/db"
)

func TestSeqBefore(t *testing.T) {
	for in, want := range map[int64]int64{-3: 0, 0: 0, 1: 0, 2: 1, 41: 40} {
		if got := SeqBefore(in); got != want {
			t.Errorf("SeqBefore(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestRecordFollowUpQuestionWritesAtStartSeqAndReturnsTheNext(t *testing.T) {
	var got []db.SessionPart
	store := func(_ context.Context, _, _ string, parts []db.SessionPart) error {
		got = append(got, parts...)
		return nil
	}
	next, err := RecordFollowUpQuestion(context.Background(), store, ContinueSessionOpts{ExecutionID: "e", TenantID: "t", Message: "hi", StartSeq: 9})
	if err != nil || next != 10 {
		t.Fatalf("next = %d, err = %v; want 10, nil", next, err)
	}
	if len(got) != 1 || got[0].Seq != 9 || got[0].Kind != db.SessionPartUserMessage {
		t.Fatalf("parts = %+v, want one user_message at seq 9", got)
	}
	// A nil store must not lose the slot: the reply still needs a free seq.
	if next, err := RecordFollowUpQuestion(context.Background(), nil, ContinueSessionOpts{StartSeq: 0}); err != nil || next != 1 {
		t.Errorf("nil store: next = %d, err = %v; want 1, nil", next, err)
	}
}
