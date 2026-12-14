package messaging

import (
	"context"
	"testing"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/channels"
)

// TestListConnectorKinds proves the availability map drives the response: only registered kinds
// are available; an empty Service (nothing wired) reports nothing available.
func TestListConnectorKinds(t *testing.T) {
	svc := New(nil, nil, nil, nil)
	// Nothing wired yet: nothing available.
	resp, err := svc.ListConnectorKinds(context.Background(), connect.NewRequest(&apiv1.ListConnectorKindsRequest{}))
	if err != nil {
		t.Fatalf("ListConnectorKinds: %v", err)
	}
	if len(resp.Msg.Kinds) != 3 {
		t.Fatalf("want 3 kinds, got %d", len(resp.Msg.Kinds))
	}
	for _, k := range resp.Msg.Kinds {
		if k.Available {
			t.Errorf("%s should not be available before SetConnectorKinds", k.Kind)
		}
	}

	svc.SetConnectorKinds([]string{channels.KindSlack})
	resp, err = svc.ListConnectorKinds(context.Background(), connect.NewRequest(&apiv1.ListConnectorKindsRequest{}))
	if err != nil {
		t.Fatalf("ListConnectorKinds: %v", err)
	}
	got := map[string]bool{}
	for _, k := range resp.Msg.Kinds {
		got[k.Kind] = k.Available
	}
	if !got[channels.KindSlack] || got[channels.KindDiscord] || got[channels.KindTelegram] {
		t.Errorf("want exactly slack available, got %+v", resp.Msg.Kinds)
	}

	svc.SetConnectorKinds([]string{channels.KindSlack, channels.KindDiscord, channels.KindTelegram})
	resp, err = svc.ListConnectorKinds(context.Background(), connect.NewRequest(&apiv1.ListConnectorKindsRequest{}))
	if err != nil {
		t.Fatalf("ListConnectorKinds: %v", err)
	}
	for _, k := range resp.Msg.Kinds {
		if !k.Available {
			t.Errorf("%s should be available after SetConnectorKinds", k.Kind)
		}
		if k.DisplayName == "" {
			t.Errorf("%s missing display name", k.Kind)
		}
	}
}

// TestGetMessagingAccess pins the admin / write / read-only matrix. These need no DB.
func TestGetMessagingAccess(t *testing.T) {
	svc := New(nil, nil, nil, nil)

	// No identity in context ⇒ all false.
	resp, err := svc.GetMessagingAccess(context.Background(), connect.NewRequest(&apiv1.GetMessagingAccessRequest{}))
	if err != nil {
		t.Fatalf("GetMessagingAccess: %v", err)
	}
	if resp.Msg.CanWrite || resp.Msg.CanPair || resp.Msg.IsAdmin {
		t.Errorf("no identity should grant nothing, got %+v", resp.Msg)
	}

	cases := []struct {
		name                string
		id                  auth.ResolvedIdentity
		wantWrite, wantPair bool
	}{
		{"admin", auth.ResolvedIdentity{IsAdmin: true}, true, true},
		{"write+pair", auth.ResolvedIdentity{Entitlements: []string{"messaging:read", "messaging:write", "messaging:pair"}}, true, true},
		{"read only", auth.ResolvedIdentity{Entitlements: []string{"messaging:read"}}, false, false},
		{"wildcard", auth.ResolvedIdentity{Entitlements: []string{"*"}}, true, true},
		{"resource wildcard action", auth.ResolvedIdentity{Entitlements: []string{"messaging:*"}}, true, true},
	}
	for _, tc := range cases {
		ctx := auth.WithIdentity(context.Background(), tc.id)
		resp, err := svc.GetMessagingAccess(ctx, connect.NewRequest(&apiv1.GetMessagingAccessRequest{}))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if resp.Msg.CanWrite != tc.wantWrite || resp.Msg.CanPair != tc.wantPair {
			t.Errorf("%s: canWrite=%v canPair=%v, want %v/%v", tc.name, resp.Msg.CanWrite, resp.Msg.CanPair, tc.wantWrite, tc.wantPair)
		}
	}
}
