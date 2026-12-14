package slack

import (
	"regexp"
	"strconv"
	"strings"
)

// ToMrkdwn converts neutral Markdown into Slack's mrkdwn dialect.
//
// Slack mrkdwn rules (https://docs.slack.dev/reference/block-kit/blocks#text_blocks):
//   - bold *text*, italic _text_, strike ~text~, inline `code`
//   - links <url|label>; bare URLs are auto-linked
//   - NO CommonMark: **bold**, __italic__, [label](url), *bullets* and # headings do not render
//
// Conversion is LINE-BASED. Inside a ``` fenced block the text is copied verbatim (the language
// tag is dropped — Slack ignores it and keeps the fence plain). Outside fences, inline `code`
// spans are protected (no conversion inside them), then links, bold/italic/strike, headings and
// list markers are mapped. `&`, `<`, `>` are escaped so literal markup in text renders literally.
//
// Idempotence is NOT required: the Slack Connector deliberately does NOT implement
// channels.MarkdownProvider, so the bridge hands it raw Markdown exactly once (see plan D22).
func ToMrkdwn(md string) string {
	lines := strings.Split(md, "\n")
	out := make([]string, 0, len(lines))
	inFence := false
	for _, ln := range lines {
		if isFenceMarker(ln) {
			// Drop the language tag: ```go → ```. Content inside the fence is verbatim.
			out = append(out, "```")
			inFence = !inFence
			continue
		}
		if inFence {
			out = append(out, ln)
			continue
		}
		out = append(out, convertLine(ln))
	}
	return strings.Join(out, "\n")
}

func isFenceMarker(ln string) bool {
	return strings.HasPrefix(strings.TrimLeft(ln, " \t"), "```")
}

// --- inline conversions ------------------------------------------------------

// codeSpanRe matches `…` spans (single backticks; fences never reach convertLine).
var codeSpanRe = regexp.MustCompile("`[^`\n]+`")

var (
	// boldRe: **x** or __x__.
	boldRe   = regexp.MustCompile(`\*\*(.+?)\*\*`)
	underRe  = regexp.MustCompile(`__(.+?)__`)
	strikeRe = regexp.MustCompile(`~~(.+?)~~`)
	linkRe   = regexp.MustCompile(`\[([^\]]*)\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	italStar = regexp.MustCompile(`\*([^*\n]+)\*`)
	italUnd  = regexp.MustCompile(`_([^_\n]+)_`)
	headRe   = regexp.MustCompile(`^#{1,6}\s+(.*)$`)
	// listBulletRe: an unordered list marker (- / * / + followed by space).
	listBulletRe = regexp.MustCompile(`^(\s*)[-*+]\s+`)
	// orderedItemRe: an ordered list item ("1. text") — already valid mrkdwn, kept as-is.
	orderedItemRe = regexp.MustCompile(`^(\s*)\d+\.\s+`)
)

func convertLine(ln string) string {
	// Protect inline code spans.
	spans := codeSpanRe.FindAllString(ln, -1)
	for i, s := range spans {
		ln = strings.Replace(ln, s, "\x00code"+strconv.Itoa(i)+"\x00", 1)
	}
	// Blockquote marker is preserved literally.
	quote := ""
	if strings.HasPrefix(ln, "> ") {
		quote = "> "
		ln = strings.TrimPrefix(ln, "> ")
	}
	// Headings: "# H" → "*H*" (Slack has no headings; bold stands in).
	if m := headRe.FindStringSubmatch(ln); m != nil {
		return escapeAndEmphasize(quote+"*"+strings.TrimSpace(m[1])+"*", spans, nil)
	}
	// Unordered list markers → "• ".
	if listBulletRe.MatchString(ln) && !orderedItemRe.MatchString(ln) {
		ln = listBulletRe.ReplaceAllString(ln, "$1• ")
	}
	// Convert links to <url|label>, masking them out of the escape pass.
	var links []string
	for {
		loc := linkRe.FindStringSubmatchIndex(ln)
		if loc == nil {
			break
		}
		label := ln[loc[2]:loc[3]]
		url := ln[loc[4]:loc[5]]
		ln = ln[:loc[0]] + "\x00link" + strconv.Itoa(len(links)) + "\x00" + ln[loc[1]:]
		links = append(links, "<"+url+"|"+label+">")
	}
	return escapeAndEmphasize(quote+ln, spans, links)
}

// escapeAndEmphasize escapes the markup characters, converts emphasis, then restores the
// masked links and code spans.
func escapeAndEmphasize(ln string, spans, links []string) string {
	// Escape & < > (the masked placeholders contain none).
	ln = strings.ReplaceAll(ln, "&", "&amp;")
	ln = strings.ReplaceAll(ln, "<", "&lt;")
	ln = strings.ReplaceAll(ln, ">", "&gt;")
	// Bold forms first (**, __) — masked so the italics pass cannot eat their single stars.
	var bolds []string
	for {
		loc := findFirst(ln, boldRe, underRe)
		if loc[0] < 0 {
			break
		}
		bolds = append(bolds, ln[loc[2]:loc[3]])
		ln = ln[:loc[0]] + "\x00b" + strconv.Itoa(len(bolds)-1) + "\x00" + ln[loc[1]:]
	}
	// Single-star / single-underscore italics.
	ln = italStar.ReplaceAllString(ln, "_${1}_")
	ln = italUnd.ReplaceAllString(ln, "_${1}_")
	// Strike.
	ln = strikeRe.ReplaceAllString(ln, "~$1~")
	// Restore bold spans.
	for i, s := range bolds {
		ln = strings.Replace(ln, "\x00b"+strconv.Itoa(i)+"\x00", "*"+s+"*", 1)
	}
	// Restore links and code spans.
	for i, s := range links {
		ln = strings.Replace(ln, "\x00link"+strconv.Itoa(i)+"\x00", s, 1)
	}
	for i, s := range spans {
		ln = strings.Replace(ln, "\x00code"+strconv.Itoa(i)+"\x00", s, 1)
	}
	return ln
}

// findFirst returns the SubmatchIndex of the earliest match among the given regexes on s:
// all -1 when none match.
func findFirst(s string, res ...*regexp.Regexp) []int {
	best := []int{-1, -1, -1, -1}
	for _, re := range res {
		loc := re.FindStringSubmatchIndex(s)
		if loc == nil {
			continue
		}
		if best[0] < 0 || loc[0] < best[0] {
			best = loc
		}
	}
	return best
}
