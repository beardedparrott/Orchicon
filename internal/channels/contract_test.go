package channels_test

import (
	"testing"

	"github.com/beardedparrott/orchicon/internal/channels/channeltest"
)

// TestFakeConnectorContract runs the full connector contract suite against the in-memory
// FakeConnector. The name contains "Contract" so `go test -run Contract ./internal/channels/...`
// selects it (AC1). The later connector tasks run the SAME suite against their real connector
// plus a fake platform server.
func TestFakeConnectorContract(t *testing.T) {
	channeltest.RunConnectorContract(t, channeltest.FakeFactory)
}
