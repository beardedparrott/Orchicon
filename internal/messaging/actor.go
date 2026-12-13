// actor.go — the acting-as context (Messaging epic, task 2). Downstream inbound handlers (the
// bridge, commands) read the LINK from here and the identity from auth.FromContext — the same
// accessors every RPC handler uses. No parallel identity type exists.

package messaging

import (
	"context"
)

// LinkInfo is the messaging link an inbound event acted as.
type LinkInfo struct {
	LinkID         string
	ConnectionID   string
	PlatformUserID string
	ChatRef        string
}

type linkCtxKey struct{}

// WithLink stores the acting link in the context.
func WithLink(ctx context.Context, l LinkInfo) context.Context {
	return context.WithValue(ctx, linkCtxKey{}, l)
}

// LinkFromContext returns the acting link, or false when the event was not link-scoped.
func LinkFromContext(ctx context.Context) (LinkInfo, bool) {
	l, ok := ctx.Value(linkCtxKey{}).(LinkInfo)
	return l, ok
}
