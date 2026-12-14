package slack

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	slackapi "github.com/slack-go/slack"

	"github.com/beardedparrott/orchicon/internal/channels"
)

// maxActionButtonElements is Slack's cap on one actions block (plan D7).
const maxActionButtonElements = 25

// Send delivers an outgoing message (plan D7): Markdown → mrkdwn, split at Limits().MaxTextLen
// with one chat.postMessage per chunk, buttons on the LAST chunk as actions blocks of ≤ 25.
// The returned ref identifies the FIRST chunk's message (edits target it).
func (c *Connector) Send(ctx context.Context, m channels.OutMsg) (channels.PlatformMsgRef, error) {
	if len(m.Buttons) > c.Limits().MaxButtonsPerMsg {
		return channels.PlatformMsgRef{}, fmt.Errorf("slack: %d buttons exceed the per-message cap %d",
			len(m.Buttons), c.Limits().MaxButtonsPerMsg)
	}
	for _, b := range m.Buttons {
		if err := b.Validate(); err != nil {
			return channels.PlatformMsgRef{}, err
		}
	}
	converted := ToMrkdwn(m.Text)
	chunks := channels.SplitText(converted, c.Limits().MaxTextLen)
	if len(chunks) == 0 {
		chunks = []string{""}
	}

	var firstTS string
	for i, chunk := range chunks {
		blocks := blocksFor(chunk)
		if i == len(chunks)-1 && len(m.Buttons) > 0 {
			blocks = append(blocks, buttonBlocks(m.Buttons)...)
		}
		opts := []slackapi.MsgOption{
			// Blocks carry the rich rendering, but the `text` fallback is ALWAYS sent too:
			// notifications, search and conversation history (which the bridge's reply waits on)
			// read the legacy text field, and a blocks-only post leaves it empty.
			slackapi.MsgOptionText(chunk, false),
			slackapi.MsgOptionBlocks(blocks...),
		}
		if m.ThreadRef != "" {
			opts = append(opts, slackapi.MsgOptionTS(m.ThreadRef))
		}
		_, ts, err := c.api.PostMessageContext(ctx, m.ChatRef, opts...)
		if err != nil {
			return channels.PlatformMsgRef{}, wrapErr(err)
		}
		if i == 0 {
			firstTS = ts
		}
	}
	return channels.PlatformMsgRef{ChatRef: m.ChatRef, ThreadRef: m.ThreadRef, MessageID: firstTS}, nil
}

// Edit replaces the content of a previously sent message (plan D8): chat.update on the first
// chunk only; an overflow is truncated ("…" appended).
func (c *Connector) Edit(ctx context.Context, ref channels.PlatformMsgRef, m channels.OutMsg) error {
	if !c.Limits().CanEdit {
		return channels.ErrNotSupported
	}
	converted := ToMrkdwn(m.Text)
	if len(converted) > c.Limits().MaxTextLen {
		converted = strings.TrimRight(converted[:c.Limits().MaxTextLen-1], " ") + "…"
	}
	_, _, _, err := c.api.UpdateMessageContext(ctx, ref.ChatRef, ref.MessageID,
		slackapi.MsgOptionText(converted, false),
		slackapi.MsgOptionBlocks(blocksFor(converted)...))
	return wrapErr(err)
}

// blocksFor renders one text chunk as a section block (with a text fallback in `text`).
func blocksFor(text string) []slackapi.Block {
	section := slackapi.NewSectionBlock(
		slackapi.NewTextBlockObject(slackapi.MarkdownType, text, false, false),
		nil, nil,
	)
	return []slackapi.Block{section}
}

// buttonBlocks renders buttons as actions blocks of ≤ 25 elements. Each button's action_id is
// the Button.ID (de-duplicated with a #i suffix when repeated); the value is the opaque payload.
//
// NOTE on the 2KB payload: Slack documents a 2000-CHARACTER cap on a button value while the
// shared channels.MaxButtonPayload is 2048 bytes; the connector enforces the shared cap and a
// real Slack call with a 2001–2048-byte value fails with invalid_blocks (recorded limit, plan D7).
func buttonBlocks(buttons []channels.Button) []slackapi.Block {
	var blocks []slackapi.Block
	seen := map[string]int{}
	for i, b := range buttons {
		if i%maxActionButtonElements == 0 {
			blocks = append(blocks, slackapi.NewActionBlock(fmt.Sprintf("orchicon_actions_%d", i/maxActionButtonElements)))
		}
		actionID := b.ID
		if n, dup := seen[b.ID]; dup {
			actionID = fmt.Sprintf("%s#%d", b.ID, n+1)
		}
		seen[b.ID]++
		btn := slackapi.NewButtonBlockElement(
			actionID,
			string(b.Payload),
			slackapi.NewTextBlockObject(slackapi.PlainTextType, b.Label, false, false),
		)
		switch b.Style {
		case channels.ButtonPrimary:
			btn = btn.WithStyle(slackapi.StylePrimary)
		case channels.ButtonDanger:
			btn = btn.WithStyle(slackapi.StyleDanger)
		default:
			// ButtonDefault ⇒ omit style (Slack's default).
		}
		last := blocks[len(blocks)-1].(*slackapi.ActionBlock)
		last.Elements.ElementSet = append(last.Elements.ElementSet, btn)
	}
	return blocks
}

// UploadFile sends a file through Slack's current external-upload flow (plan D10):
// files.getUploadURLExternal → POST bytes → files.completeUploadExternal.
// Docs: https://docs.slack.dev/messaging/working-with-files
func (c *Connector) UploadFile(ctx context.Context, chatRef, name, mime string, r io.Reader) error {
	data, err := readAll(r)
	if err != nil {
		return err
	}
	max := c.Limits().MaxFileBytes
	if max > 0 && int64(len(data)) > max {
		return fmt.Errorf("slack: file of %d bytes exceeds the limit %d", len(data), max)
	}
	up, err := c.api.GetUploadURLExternalContext(ctx, slackapi.GetUploadURLExternalParameters{
		FileName: name,
		FileSize: len(data),
		AltTxt:   name,
	})
	if err != nil {
		return wrapErr(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, up.UploadURL, bytes.NewReader(data))
	if err != nil {
		return err
	}
	if mime != "" {
		req.Header.Set("Content-Type", mime)
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("slack: upload failed (%s): %s", resp.Status, body)
	}
	_, err = c.api.CompleteUploadExternalContext(ctx, slackapi.CompleteUploadExternalParameters{
		Files:   []slackapi.FileSummary{{ID: up.FileID, Title: name}},
		Channel: chatRef,
	})
	return wrapErr(err)
}

// DownloadFile fetches a platform file: files.info → url_private_download → GET with the bot
// token (plan D10). Needs the files:read scope, which the manifest grants.
func (c *Connector) DownloadFile(ctx context.Context, f channels.FileRef) (io.ReadCloser, string, error) {
	info, _, _, err := c.api.GetFileInfoContext(ctx, f.ID, 1, 1)
	if err != nil {
		return nil, "", wrapErr(err)
	}
	url := info.URLPrivateDownload
	if url == "" {
		return nil, "", fmt.Errorf("slack: file %q has no private download URL", f.ID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	// The bot token authorises the private download.
	req.Header.Set("Authorization", "Bearer "+c.botToken)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, "", fmt.Errorf("slack: download failed (%s)", resp.Status)
	}
	mime := info.Mimetype
	if mime == "" {
		mime = resp.Header.Get("Content-Type")
	}
	return resp.Body, mime, nil
}

// httpClient returns the connector's HTTP client (default when none configured).
func (c *Connector) httpClient() *http.Client {
	if c.opts.HTTPClient != nil {
		return c.opts.HTTPClient
	}
	return http.DefaultClient
}
