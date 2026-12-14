package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	slackapi "github.com/slack-go/slack"
)

// UserClient drives the Slack Web API AS THE SELF-TEST USER (a separate Slack account from the
// bot). It is used only by messaging.RunSelfTest to exercise the inbound path end-to-end. It
// holds a user token (xoxp-) and never the bot token.
type UserClient struct {
	api    *slackapi.Client
	userID string
	http   *http.Client
}

// NewUserClient builds a client authenticated as the test user and resolves its Slack user id
// via auth.test. userToken must be an xoxp- token.
func NewUserClient(ctx context.Context, o Options, userToken string) (*UserClient, error) {
	opts := []slackapi.Option{slackapi.OptionAPIURL(apiURL(o))}
	if o.HTTPClient != nil {
		opts = append(opts, slackapi.OptionHTTPClient(o.HTTPClient))
	}
	api := slackapi.New(userToken, opts...)
	at, err := api.AuthTestContext(ctx)
	if err != nil {
		return nil, wrapErr(err)
	}
	hc := o.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	return &UserClient{api: api, userID: at.UserID, http: hc}, nil
}

// UserID returns the test user's Slack user id.
func (u *UserClient) UserID() string { return u.userID }

// OpenIMWith opens (or resumes) the DM between the test user and the bot, returning its id.
func (u *UserClient) OpenIMWith(ctx context.Context, botUserID string) (string, error) {
	ch, _, _, err := u.api.OpenConversationContext(ctx, &slackapi.OpenConversationParameters{
		Users:    []string{botUserID},
		ReturnIM: true,
	})
	if err != nil {
		return "", wrapErr(err)
	}
	return ch.ID, nil
}

// Post sends a plain-text message as the test user and returns the message ts.
func (u *UserClient) Post(ctx context.Context, channelID, text string) (string, error) {
	_, ts, err := u.api.PostMessageContext(ctx, channelID, slackapi.MsgOptionText(text, false))
	if err != nil {
		return "", wrapErr(err)
	}
	return ts, nil
}

// UploadImage uploads bytes as the test user through Slack's external-upload flow and returns the
// file id. Used by the self-test's image step.
func (u *UserClient) UploadImage(ctx context.Context, channelID, name string, data []byte) (string, error) {
	up, err := u.api.GetUploadURLExternalContext(ctx, slackapi.GetUploadURLExternalParameters{
		FileName: name,
		FileSize: len(data),
	})
	if err != nil {
		return "", wrapErr(err)
	}
	req, rerr := http.NewRequestWithContext(ctx, http.MethodPost, up.UploadURL, bytes.NewReader(data))
	if rerr != nil {
		return "", rerr
	}
	req.Header.Set("Content-Type", http.DetectContentType(data))
	resp, rerr := u.http.Do(req)
	if rerr != nil {
		return "", rerr
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("slack: upload returned %s", resp.Status)
	}
	if _, err := u.api.CompleteUploadExternalContext(ctx, slackapi.CompleteUploadExternalParameters{
		Files:    []slackapi.FileSummary{{ID: up.FileID, Title: name}},
		Channels: []string{channelID},
	}); err != nil {
		return "", wrapErr(err)
	}
	return up.FileID, nil
}

// History returns the channel's messages, oldest-first, filtered to those with ts > oldestTS.
func (u *UserClient) History(ctx context.Context, channelID, oldestTS string) ([]slackapi.Message, error) {
	resp, err := u.api.GetConversationHistoryContext(ctx, &slackapi.GetConversationHistoryParameters{
		ChannelID: channelID,
		Oldest:    oldestTS,
		Limit:     200,
	})
	if err != nil {
		return nil, wrapErr(err)
	}
	// conversations.history returns newest-first; reverse to oldest-first for stable iteration.
	msgs := resp.Messages
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

// WaitForBotReply polls the channel until a message from botUserID with ts > afterTS satisfies
// match, or ctx is done. Slack has no push for "the bot replied", so polling is the only way.
func (u *UserClient) WaitForBotReply(ctx context.Context, channelID, afterTS, botUserID string, match func(slackapi.Message) bool) (slackapi.Message, error) {
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		msgs, err := u.History(ctx, channelID, afterTS)
		if err != nil {
			return slackapi.Message{}, err
		}
		for _, m := range msgs {
			// A bot's history messages carry bot_id, never the U… id auth.test reports, so any
			// bot message counts; user == botUserID also matches a non-bot sender shaped like one.
			if m.BotID == "" && m.User != botUserID {
				continue
			}
			if match == nil || match(m) {
				return m, nil
			}
		}
		select {
		case <-ctx.Done():
			return slackapi.Message{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

// ButtonValue walks a message's Block Kit actions and returns the action_id + value of the first
// button whose label contains labelContains. It reads the blocks generically (marshal → walk) so
// it does not depend on slack-go's block type assertions surviving a history round-trip.
func ButtonValue(m slackapi.Message, labelContains string) (actionID, value string, ok bool) {
	if len(m.Blocks.BlockSet) == 0 {
		return "", "", false
	}
	raw, err := json.Marshal(m.Blocks)
	if err != nil {
		return "", "", false
	}
	var blocks []map[string]any
	if json.Unmarshal(raw, &blocks) != nil {
		return "", "", false
	}
	for _, blk := range blocks {
		if blk["type"] != "actions" {
			continue
		}
		els, _ := blk["elements"].([]any)
		for _, e := range els {
			em, ok := e.(map[string]any)
			if !ok || em["type"] != "button" {
				continue
			}
			label := buttonLabel(em["text"])
			if labelContains == "" || strings.Contains(label, labelContains) {
				if aid, aok := em["action_id"].(string); aok {
					if val, vok := em["value"].(string); vok {
						return aid, val, true
					}
				}
			}
		}
	}
	return "", "", false
}

// buttonLabel extracts the plain-text label of a button element's text object.
func buttonLabel(v any) string {
	tm, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	if s, ok := tm["text"].(string); ok {
		return s
	}
	if s, ok := tm["plain_text"].(string); ok {
		return s
	}
	return ""
}