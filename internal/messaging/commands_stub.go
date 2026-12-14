// commands_stub.go — temporary compile placeholders; replaced by the real /model and /fullsend
// implementations in commands_model.go / commands_fullsend.go (steps 7–8).
package messaging

import (
	"context"

	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/commands"
)

func (b *Bridge) cmdModel(ctx context.Context, c *cmdCtx, inv commands.Invocation) error {
	b.reply(ctx, c, cmdNotAvailable)
	return nil
}

func (b *Bridge) cmdFullsend(ctx context.Context, c *cmdCtx, inv commands.Invocation) error {
	b.reply(ctx, c, cmdNotAvailable)
	return nil
}

func (b *Bridge) confirmFullsend(ctx context.Context, li LinkInfo, ev channels.InboundEvent, p ButtonPayload) error {
	return nil
}

func (b *Bridge) fullsendLoop(ctx context.Context) {}