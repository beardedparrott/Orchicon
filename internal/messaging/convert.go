// Package messaging implements the MessagingService (Messaging epic, task 1): chat-platform
// connections and per-user links, with credential values written only through the tenant secrets
// store and NEVER returned.
package messaging

import (
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// connectionView renders a connection row for the wire. It carries credential secret ids and
// OWNERSHIP ONLY — never a secret value, and never the plaintext. The `credentials` list is sorted
// by key for deterministic output.
func connectionView(r db.MessagingConnectionRow) *apiv1.MessagingConnection {
	refs := make([]*apiv1.MessagingCredentialRef, 0, len(r.CredentialSecrets))
	for _, k := range sortedKeys(r.CredentialSecrets) {
		c := r.CredentialSecrets[k]
		refs = append(refs, &apiv1.MessagingCredentialRef{
			Key:      k,
			SecretId: c.SecretID,
			Owned:    c.Owned,
		})
	}
	c := &apiv1.MessagingConnection{
		Id:          r.ID,
		TenantId:    r.TenantID,
		Kind:        r.Kind,
		DisplayName: r.DisplayName,
		Enabled:     r.Enabled,
		Credentials: refs,
		Status:      r.Status,
		LastError:   r.LastError,
		CreatedAt:   timestamppb.New(r.CreatedAt),
		UpdatedAt:   timestamppb.New(r.UpdatedAt),
	}
	if r.LastEventAt != nil {
		c.LastEventAt = timestamppb.New(*r.LastEventAt)
	}
	return c
}

// linkView renders a link row for the wire.
func linkView(r db.MessagingLinkRow) *apiv1.MessagingLink {
	l := &apiv1.MessagingLink{
		Id:                  r.ID,
		TenantId:            r.TenantID,
		ConnectionId:        r.ConnectionID,
		PlatformUserId:      r.PlatformUserID,
		PlatformDmRef:       r.PlatformDMRef,
		PlatformDisplayName: r.PlatformDisplayName,
		OrchiconUserId:      r.OrchiconUserID,
		RoleSnapshot:        r.RoleSnapshot,
		DefaultProjectId:    r.DefaultProjectID,
		DefaultMode:         r.DefaultMode,
		FavouriteModelRefs:  r.FavouriteModelRefs,
		AlertPrefsJson:      string(r.AlertPrefs),
		QuietHours: &apiv1.MessagingQuietHours{
			Start: r.QuietHoursStart,
			End:   r.QuietHoursEnd,
			Tz:    r.QuietHoursTZ,
		},
		FullsendTtlSeconds: int32(r.FullsendTTLSeconds),
		CreatedAt:          timestamppb.New(r.CreatedAt),
		UpdatedAt:          timestamppb.New(r.UpdatedAt),
	}
	if r.DefaultModelRef != nil {
		l.DefaultModelRef = *r.DefaultModelRef
	}
	if r.RevokedAt != nil {
		l.RevokedAt = timestamppb.New(*r.RevokedAt)
	}
	if l.FavouriteModelRefs == nil {
		l.FavouriteModelRefs = []string{}
	}
	if l.RoleSnapshot == nil {
		l.RoleSnapshot = []string{}
	}
	return l
}

// connectionSnapshot is the audit view of a connection: keys and settings, NEVER values.
type connectionSnapshot struct {
	Kind           string   `json:"kind"`
	DisplayName    string   `json:"display_name"`
	Enabled        bool     `json:"enabled"`
	CredentialKeys []string `json:"credential_keys"`
}

func snapshotConnection(r db.MessagingConnectionRow) connectionSnapshot {
	return connectionSnapshot{
		Kind:           r.Kind,
		DisplayName:    r.DisplayName,
		Enabled:        r.Enabled,
		CredentialKeys: sortedKeys(r.CredentialSecrets),
	}
}

// linkSnapshot is the audit view of a link.
type linkSnapshot struct {
	ConnectionID       string   `json:"connection_id"`
	PlatformUserID     string   `json:"platform_user_id"`
	OrchiconUserID     string   `json:"orchicon_user_id"`
	DefaultProjectID   string   `json:"default_project_id"`
	DefaultMode        string   `json:"default_mode"`
	DefaultModelRef    string   `json:"default_model_ref,omitempty"`
	FavouriteModelRefs []string `json:"favourite_model_refs"`
	QuietHours         string   `json:"quiet_hours"`
	FullsendTTLSeconds int      `json:"fullsend_ttl_seconds"`
}

func snapshotLink(r db.MessagingLinkRow) linkSnapshot {
	ref := ""
	if r.DefaultModelRef != nil {
		ref = *r.DefaultModelRef
	}
	return linkSnapshot{
		ConnectionID:       r.ConnectionID,
		PlatformUserID:     r.PlatformUserID,
		OrchiconUserID:     r.OrchiconUserID,
		DefaultProjectID:   r.DefaultProjectID,
		DefaultMode:        r.DefaultMode,
		DefaultModelRef:    ref,
		FavouriteModelRefs: r.FavouriteModelRefs,
		QuietHours:         r.QuietHoursStart + "-" + r.QuietHoursEnd + " " + r.QuietHoursTZ,
		FullsendTTLSeconds: r.FullsendTTLSeconds,
	}
}
