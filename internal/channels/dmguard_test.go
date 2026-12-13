package channels

import (
	"context"
	"log/slog"
	"testing"
)

func TestDMOnly(t *testing.T) {
	var got []InboundEvent
	sink := DMOnly(SinkFunc(func(_ context.Context, ev InboundEvent) error {
		got = append(got, ev)
		return nil
	}), slog.Default())

	ctx := context.Background()
	cases := []struct {
		name string
		kind ChatKind
		pass bool
	}{
		{"dm passes", ChatDM, true},
		{"group dropped", ChatGroup, false},
		{"channel dropped", ChatChannel, false},
		{"empty dropped (fail closed)", "", false},
	}
	for _, tc := range cases {
		ev := InboundEvent{Kind: EventMessage, ChatKind: tc.kind, MessageID: tc.name, Text: "hi"}
		if err := sink.Deliver(ctx, ev); err != nil {
			t.Fatalf("%s: Deliver: %v", tc.name, err)
		}
		if len(got) > 0 && got[len(got)-1].MessageID == tc.name && !tc.pass {
			t.Errorf("%s: event reached the sink, want dropped", tc.name)
		}
		if tc.pass && len(got) == 0 {
			t.Errorf("%s: event was dropped, want delivered", tc.name)
		}
		if tc.pass {
			got = got[:len(got)-1] // reset for the next case
		}
	}
	if len(got) != 0 {
		t.Errorf("%d unexpected deliveries", len(got))
	}
}
