// Package slack is the Slack connector (Messaging epic, task 8/11).
//
// It speaks Slack's current API set:
//   - Socket Mode for inbound events — an outbound websocket, so the operator's host needs no
//     public URL. Docs: https://docs.slack.dev/apis/events-api/using-socket-mode
//   - Block Kit + mrkdwn for outbound messages. Docs:
//     https://docs.slack.dev/block-kit/blocks and https://docs.slack.dev/reference/block-kit/blocks
//   - The current external file-upload flow (files.getUploadURLExternal + files.completeUploadExternal).
//     Docs: https://docs.slack.dev/messaging/working-with-files
//   - The app manifest schema for the "create app from manifest" pre-fill link:
//     https://docs.slack.dev/reference/app-manifest and
//     https://docs.slack.dev/app-manifests/configuring-apps-with-app-manifests
//
// IM-only rule: the connector accepts only `message` events with channel_type == "im" at the
// source — channels, groups and mpims are acked and dropped here, never handed to the Sink.
//
// Import rule: this package imports internal/channels and internal/channels/commands plus
// slack-go and stdlib ONLY — never internal/db, internal/messaging or the control plane.
package slack
