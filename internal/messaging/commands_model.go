// commands_model.go — /model: show/set/reset/list/browse + favourites (Messaging epic, task 6/11).
//
// The list chain is driven entirely by signed buttons over the same modelcatalog the TUI uses;
// the parity test in internal/modelcatalog binds the two listings. CLI-discovery adapters are slow
// (opencode-CLI), so their model page posts "🔎 Looking up models…" first and EDITS the row when
// the lookup finishes.
package messaging

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	connect "connectrpc.com/connect"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/adapter"
	"github.com/beardedparrott/orchicon/internal/channels"
	"github.com/beardedparrott/orchicon/internal/channels/commands"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/middleware"
	"github.com/beardedparrott/orchicon/internal/modelcatalog"
)

// degradedWarning is the exact text the work item pins for a degraded catalog.
const degradedWarning = "⚠ List may be incomplete (live check failed, showing the built-in catalog)"

// lookingUp is the CLI-discovery placeholder line.
const lookingUp = "🔎 Looking up models…"

// maxModelButtons caps the buttons a model page carries (Use + fav per row would be 30+).
const maxModelButtons = 20

// cmdModel is the /model entry point.
func (b *Bridge) cmdModel(ctx context.Context, c *cmdCtx, inv commands.Invocation) error {
	if b.opts.Catalog == nil || b.opts.Control == nil {
		b.reply(ctx, c, cmdNotAvailable)
		return nil
	}
	if len(inv.Args) == 0 {
		return b.modelShow(ctx, c)
	}
	switch strings.ToLower(inv.Args[0]) {
	case "reset":
		return b.modelReset(ctx, c)
	case "list":
		return b.modelList(ctx, c, inv.Args[1:])
	case "browse":
		return b.modelAdapters(ctx, c, "Browse adapters:")
	case "use", "fav":
		return b.modelAction(ctx, c, strings.ToLower(inv.Args[0]), inv.Args[1:])
	}
	// Anything else: try a full adapter/provider/model ref.
	return b.modelSet(ctx, c, strings.Join(inv.Args, " "))
}

// modelShow: current ref + source, favourites as ⭐ buttons.
func (b *Bridge) modelShow(ctx context.Context, c *cmdCtx) error {
	convID := b.currentOrEmpty(ctx, c)
	curRef := ""
	if convID != "" {
		if ref, _, err := b.opts.Control.ResolveConversationModel(ctx, convID); err == nil {
			curRef = ref
		}
	}
	var sb strings.Builder
	if curRef == "" {
		sb.WriteString("🤖 Model: none (no model configured)\n")
	} else {
		sb.WriteString("🤖 Model: " + curRef + "\n")
	}
	favs := c.link.FavouriteModelRefs
	if len(favs) == 0 {
		sb.WriteString("No favourites yet — ⭐ on any model in `/model list <adapter>/<provider>`.")
		b.reply(ctx, c, strings.TrimRight(sb.String(), "\n"))
		return nil
	}
	sb.WriteString("Favourites:")
	var buttons []cmdButton
	for _, ref := range favs {
		label := "⭐ " + modelShortLabel(ref)
		if ref == curRef && curRef != "" {
			label = "✓ ⭐ " + modelShortLabel(ref)
		}
		buttons = append(buttons, cmdButton{Label: label, Action: ButtonActionCommand, Extra: "model use " + ref})
	}
	b.reply(ctx, c, sb.String(), buttons...)
	return nil
}

// modelReset clears the conversation ref; the link default (task 1) then applies.
func (b *Bridge) modelReset(ctx context.Context, c *cmdCtx) error {
	convID := b.currentOrEmpty(ctx, c)
	if convID == "" {
		if _, err := b.ensureConversation(ctx, c); err != nil {
			b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
			return nil
		}
		b.reply(ctx, c, "Model ref cleared.")
		return nil
	}
	if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceSetConversationModelProcedure); err != nil {
		b.reply(ctx, c, "You don't have permission to change the model.")
		return nil
	}
	if _, err := b.opts.Control.SetConversationModel(ctx, connect.NewRequest(&apiv1.SetConversationModelRequest{
		Id: convID, ModelRef: "",
	})); err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	ref, src, err := b.opts.Control.ResolveConversationModel(ctx, convID)
	if err != nil || ref == "" {
		b.reply(ctx, c, "Model ref cleared.")
		return nil
	}
	b.reply(ctx, c, fmt.Sprintf("Now using %s (%s).", ref, src))
	return nil
}

// modelAction applies "use" or "fav" to a ref (button re-dispatch or text).
func (b *Bridge) modelAction(ctx context.Context, c *cmdCtx, action string, args []string) error {
	if len(args) == 0 {
		b.reply(ctx, c, modelUsage())
		return nil
	}
	ref := strings.Join(args, " ")
	switch action {
	case "use":
		return b.modelSet(ctx, c, ref)
	case "fav":
		return b.modelFav(ctx, c, ref)
	}
	return nil
}

// modelFav toggles a ref in the link's favourites (max 10).
func (b *Bridge) modelFav(ctx context.Context, c *cmdCtx, ref string) error {
	favs := append([]string(nil), c.link.FavouriteModelRefs...)
	out := make([]string, 0, len(favs))
	removed := false
	for _, f := range favs {
		if f == ref {
			removed = true
			continue
		}
		out = append(out, f)
	}
	msg := "⭐ Added " + ref + " to favourites."
	if removed {
		msg = "☆ Removed " + ref + " from favourites."
	} else {
		if len(out) >= 10 {
			b.reply(ctx, c, "Favourites are full (max 10) — remove one first.")
			return nil
		}
		out = append(out, ref)
	}
	ttx, err := b.opts.Pool.BeginTenantTx(ctx, c.tenantID)
	if err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	if _, err := db.UpdateMessagingLink(ctx, ttx.Tx, c.tenantID, c.link.ID, db.UpdateMessagingLinkFields{
		FavouriteModelRefs: &out,
	}); err != nil {
		_ = ttx.Rollback(ctx)
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	if err := ttx.Commit(ctx); err != nil {
		_ = ttx.Rollback(ctx)
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	b.reply(ctx, c, msg)
	return nil
}

// modelSet validates a ref through the decision-24 order, then sets the conversation's
// model_ref. Any failure leaves the ref untouched.
func (b *Bridge) modelSet(ctx context.Context, c *cmdCtx, ref string) error {
	ref = strings.TrimSpace(ref)
	// (1) ParseModelRef.
	parsed, err := adapter.ParseModelRef(ref, nil)
	if err != nil {
		b.reply(ctx, c, "That doesn't look like a model ref: "+err.Error())
		return nil
	}
	// (2) Adapter ∈ kinds.
	kinds, askCapable, err := b.opts.Catalog.ListAdapters(ctx)
	if err != nil {
		b.reply(ctx, c, "⚠ "+modelcatalog.FriendlyErr(err))
		return nil
	}
	askSet := map[string]bool{}
	for _, k := range askCapable {
		askSet[k] = true
	}
	if !containsStr(kinds, parsed.Adapter) {
		b.reply(ctx, c, unknownAdapterMsg(parsed.Adapter, kinds))
		return nil
	}
	// (3) Ask-capable.
	if !askSet[parsed.Adapter] {
		b.reply(ctx, c, fmt.Sprintf("Adapter %q is workers-only. Ask-capable adapters: %s.",
			parsed.Adapter, strings.Join(askCapable, ", ")))
		return nil
	}
	// (4) Provider ∈ ListProviders.
	provs, err := b.opts.Catalog.ListProviders(ctx, parsed.Adapter)
	if err != nil {
		b.reply(ctx, c, "⚠ "+modelcatalog.FriendlyErr(err))
		return nil
	}
	provIDs := make([]string, len(provs))
	for i, p := range provs {
		provIDs[i] = p.ID
	}
	if !containsStr(provIDs, parsed.Provider) {
		b.reply(ctx, c, unknownProviderMsg(parsed.Adapter, parsed.Provider, provIDs))
		return nil
	}
	// (5) Model ∈ ListModels.
	models, _, err := b.opts.Catalog.ListModels(ctx, parsed.Adapter, parsed.Provider)
	if err != nil {
		b.reply(ctx, c, "⚠ "+modelcatalog.FriendlyErr(err))
		return nil
	}
	found := false
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.ID)
		if m.ID == parsed.Model {
			found = true
		}
	}
	if !found {
		msg := fmt.Sprintf("Unknown model %q in %s/%s.", parsed.Model, parsed.Adapter, parsed.Provider)
		if closest := topThree(parsed.Model, ids); len(closest) > 0 {
			msg += " Did you mean: " + strings.Join(closest, ", ") + "?"
		}
		b.reply(ctx, c, msg)
		return nil
	}
	// (6) Set the conversation's model_ref through the existing RPC.
	convID, err := b.ensureConversation(ctx, c)
	if err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	if err := middleware.Authorize(ctx, apiv1connect.AskOrchiconServiceSetConversationModelProcedure); err != nil {
		b.reply(ctx, c, "You don't have permission to change the model.")
		return nil
	}
	if _, err := b.opts.Control.SetConversationModel(ctx, connect.NewRequest(&apiv1.SetConversationModelRequest{
		Id: convID, ModelRef: ref,
	})); err != nil {
		b.reply(ctx, c, FailPrefix+shortReason(err.Error()))
		return nil
	}
	b.reply(ctx, c, "✓ Model set to "+ref+". Applies from your next message.")
	return nil
}

// unknownAdapterMsg is the decision-24 "Unknown adapter" reply with the valid list.
func unknownAdapterMsg(adapter string, kinds []string) string {
	msg := fmt.Sprintf("Unknown adapter %q. Valid adapters: %s.", adapter, strings.Join(kinds, ", "))
	if len(kinds) == 0 {
		return msg
	}
	var cands []commands.Candidate
	for _, k := range kinds {
		cands = append(cands, commands.Candidate{ID: k, Name: k})
	}
	if _, sugg := commands.Match(adapter, cands); len(sugg) > 0 {
		if d := commands.DidYouMean(sugg); d != "" {
			msg += " " + d
		}
	}
	return msg
}

// unknownProviderMsg is the decision-24 "Unknown provider" reply with the valid list.
func unknownProviderMsg(adapter, provider string, provIDs []string) string {
	msg := fmt.Sprintf("Unknown provider %q for %q. Valid providers: %s.", provider, adapter, strings.Join(provIDs, ", "))
	if len(provIDs) == 0 {
		return msg
	}
	var cands []commands.Candidate
	for _, p := range provIDs {
		cands = append(cands, commands.Candidate{ID: p, Name: p})
	}
	if _, sugg := commands.Match(provider, cands); len(sugg) > 0 {
		if d := commands.DidYouMean(sugg); d != "" {
			msg += " " + d
		}
	}
	return msg
}

// modelAdapters renders the adapter chain step ("/model list", "/model browse").
func (b *Bridge) modelAdapters(ctx context.Context, c *cmdCtx, header string) error {
	kinds, askCapable, err := b.opts.Catalog.ListAdapters(ctx)
	if err != nil {
		b.reply(ctx, c, "⚠ "+modelcatalog.FriendlyErr(err))
		return nil
	}
	if len(kinds) == 0 {
		b.reply(ctx, c, "No adapters configured.")
		return nil
	}
	askSet := map[string]bool{}
	for _, k := range askCapable {
		askSet[k] = true
	}
	var sb strings.Builder
	sb.WriteString(header + "\n")
	var buttons []cmdButton
	for _, k := range kinds {
		if askSet[k] {
			sb.WriteString("• " + k + "\n")
			buttons = append(buttons, cmdButton{
				Label:  k,
				Action: ButtonActionCommand,
				Extra:  "model list " + k,
			})
		} else {
			// Decision 24: non-Ask-capable adapters render "*(workers only)*" with no button.
			sb.WriteString("• " + k + " *(workers only)*\n")
		}
	}
	b.reply(ctx, c, strings.TrimRight(sb.String(), "\n"), buttons...)
	return nil
}

// modelList is the list chain: adapters → providers → model pages.
func (b *Bridge) modelList(ctx context.Context, c *cmdCtx, args []string) error {
	if len(args) == 0 {
		return b.modelAdapters(ctx, c, "Adapters:")
	}
	kinds, askCapable, err := b.opts.Catalog.ListAdapters(ctx)
	if err != nil {
		b.reply(ctx, c, "⚠ "+modelcatalog.FriendlyErr(err))
		return nil
	}
	askSet := map[string]bool{}
	for _, k := range askCapable {
		askSet[k] = true
	}

	// First token: adapter (possibly "adapter/provider" or "adapter/provider filter #page").
	first := args[0]
	adapterName, restArgs := first, args[1:]
	if i := strings.IndexByte(first, '/'); i >= 0 {
		adapterName = first[:i]
	}
	// Resolve the adapter with did-you-mean.
	var cands []commands.Candidate
	for _, k := range kinds {
		cands = append(cands, commands.Candidate{ID: k, Name: k})
	}
	best, sugg := commands.Match(adapterName, cands)
	if best == nil {
		b.reply(ctx, c, unknownAdapterMsg(adapterName, kinds))
		return nil
	}
	adapterKind := best.ID
	if !askSet[adapterKind] {
		b.reply(ctx, c, fmt.Sprintf("Adapter %q is workers-only. Ask-capable adapters: %s.",
			adapterKind, strings.Join(askCapable, ", ")))
		return nil
	}
	_ = sugg

	// "adapter" alone → providers.
	if strings.IndexByte(first, '/') < 0 {
		return b.modelProviders(ctx, c, adapterKind)
	}

	// "adapter/provider [filter] [#page]" — provider is the first segment of rest (or after '/').
	providerName := strings.SplitN(first[i2(first, '/')+1:], "/", 2)[0]
	var filterTokens []string
	page := 1
	for _, tok := range restArgs {
		if strings.HasPrefix(tok, "#") {
			if n, err := strconv.Atoi(tok[1:]); err == nil && n > 0 {
				page = n
			}
			continue
		}
		filterTokens = append(filterTokens, tok)
	}
	filter := strings.Join(filterTokens, " ")
	return b.modelPage(ctx, c, adapterKind, providerName, filter, page)
}

// i2 returns the index of the first occurrence or -1 (strings.IndexByte without importing strings twice).
func i2(s string, b byte) int { return strings.IndexByte(s, b) }

// modelProviders renders one adapter's providers.
func (b *Bridge) modelProviders(ctx context.Context, c *cmdCtx, adapterKind string) error {
	provs, err := b.opts.Catalog.ListProviders(ctx, adapterKind)
	if err != nil {
		b.reply(ctx, c, "⚠ "+modelcatalog.FriendlyErr(err))
		return nil
	}
	if len(provs) == 0 {
		b.reply(ctx, c, "No providers for "+adapterKind+".")
		return nil
	}
	var sb strings.Builder
	sb.WriteString("Providers in " + adapterKind + ":")
	var buttons []cmdButton
	for _, p := range provs {
		label := p.ID
		if p.Label != "" && p.Label != p.ID {
			label = p.Label
		}
		sb.WriteString("\n• " + label)
		buttons = append(buttons, cmdButton{
			Label:  p.ID,
			Action: ButtonActionCommand,
			Extra:  "model list " + adapterKind + "/" + p.ID,
		})
	}
	b.reply(ctx, c, strings.TrimRight(sb.String(), "\n"), buttons...)
	return nil
}

// modelPage renders one adapter/provider's model page (filter + page of 15).
func (b *Bridge) modelPage(ctx context.Context, c *cmdCtx, adapterKind, providerName, filter string, page int) error {
	// Resolve the provider with did-you-mean.
	provs, err := b.opts.Catalog.ListProviders(ctx, adapterKind)
	if err != nil {
		b.reply(ctx, c, "⚠ "+modelcatalog.FriendlyErr(err))
		return nil
	}
	var cands []commands.Candidate
	for _, p := range provs {
		cands = append(cands, commands.Candidate{ID: p.ID, Name: p.Label})
	}
	best, _ := commands.Match(providerName, cands)
	if best == nil {
		provIDs := make([]string, len(provs))
		for i, p := range provs {
			provIDs[i] = p.ID
		}
		b.reply(ctx, c, unknownProviderMsg(adapterKind, providerName, provIDs))
		return nil
	}
	providerID := best.ID

	// Current ref for the ✓ marker.
	currentRef := ""
	if convID := b.currentOrEmpty(ctx, c); convID != "" {
		if ref, _, err := b.opts.Control.ResolveConversationModel(ctx, convID); err == nil {
			currentRef = ref
		}
	}
	favSet := map[string]bool{}
	for _, f := range c.link.FavouriteModelRefs {
		favSet[f] = true
	}

	fetch := func() ([]modelcatalog.Model, bool, error) {
		return b.opts.Catalog.ListModels(ctx, adapterKind, providerID)
	}

	// CLI-discovery adapters are slow: post the placeholder first, EDIT when done.
	if !modelcatalog.UsesCatalogSourcing(adapterKind) && !b.opts.Catalog.Cached(ctx, adapterKind, providerID) {
		placeholderID, perr := b.enqueueReply(ctx, c.target, lookingUp, false)
		if perr != nil {
			b.log.Warn("messaging bridge: model placeholder enqueue failed", "error", perr)
			models, degraded, err := fetch()
			if err != nil {
				b.reply(ctx, c, "⚠ "+modelcatalog.FriendlyErr(err))
				return nil
			}
			b.renderModelPage(ctx, c, adapterKind, providerID, filter, page, models, degraded, currentRef, favSet)
			return nil
		}
		// enqueueReply already queued the placeholder; editModelPage edits it in place —
		// no second reply (that would leave a duplicate "Looking up models…" row).
		go b.editModelPage(context.WithoutCancel(ctx), c, adapterKind, providerID, filter, page, placeholderID, currentRef, favSet, fetch)
		return nil
	}

	models, degraded, err := fetch()
	if err != nil {
		b.reply(ctx, c, "⚠ "+modelcatalog.FriendlyErr(err))
		return nil
	}
	b.renderModelPage(ctx, c, adapterKind, providerID, filter, page, models, degraded, currentRef, favSet)
	return nil
}

// editModelPage fetches the model list in the background and edits the placeholder row.
func (b *Bridge) editModelPage(ctx context.Context, c *cmdCtx, adapterKind, providerID, filter string, page int, placeholderID, currentRef string, favSet map[string]bool, fetch func() ([]modelcatalog.Model, bool, error)) {
	models, _, err := fetch()
	if err != nil {
		_ = b.enqueueEdit(ctx, c.target, placeholderID, "⚠ "+modelcatalog.FriendlyErr(err))
		return
	}
	text, _ := b.renderModelPageText(adapterKind, providerID, filter, page, models, false, currentRef, favSet)
	_ = b.enqueueEdit(ctx, c.target, placeholderID, text)
}

// renderModelPage renders + posts the model page with Use/fav/nav buttons.
func (b *Bridge) renderModelPage(ctx context.Context, c *cmdCtx, adapterKind, providerID, filter string, page int, models []modelcatalog.Model, degraded bool, currentRef string, favSet map[string]bool) {
	text, pageBtns := b.renderModelPageText(adapterKind, providerID, filter, page, models, degraded, currentRef, favSet)
	var buttons []cmdButton
	for _, p := range pageBtns {
		buttons = append(buttons, cmdButton{Label: p.label, Style: p.style, Action: p.action, Extra: p.extra})
	}
	if degraded {
		text = degradedWarning + "\n" + text
	}
	b.reply(ctx, c, text, buttons...)
}

type pageBtn struct {
	label  string
	style  channels.ButtonStyle
	action string
	extra  string
}

// renderModelPageText builds the page text (row per model, Meta-style meta, ✓ current, ⭐ fav)
// and the row buttons, capped at maxModelButtons (Use buttons first, then favs, then nav).
func (b *Bridge) renderModelPageText(adapterKind, providerID, filter string, page int, models []modelcatalog.Model, degraded bool, currentRef string, favSet map[string]bool) (string, []pageBtn) {
	// Case-insensitive substring filter on ID or Label.
	var filtered []modelcatalog.Model
	for _, m := range models {
		if filter != "" &&
			!strings.Contains(strings.ToLower(m.ID), strings.ToLower(filter)) &&
			!strings.Contains(strings.ToLower(m.Label), strings.ToLower(filter)) {
			continue
		}
		filtered = append(filtered, m)
	}
	slice, actualPage, pages := commands.Page(filtered, page, commands.ModelPageSize)

	header := fmt.Sprintf("Models in %s/%s", adapterKind, providerID)
	if filter != "" {
		header += fmt.Sprintf(" matching %q", filter)
	}
	var sb strings.Builder
	if pages == 0 {
		sb.WriteString(header + " — no models\n")
	} else {
		sb.WriteString(fmt.Sprintf("%s — page %d/%d (%d total)\n", header, actualPage, pages, len(filtered)))
	}
	var useBtns, favBtns []pageBtn
	for i, m := range slice {
		rowNum := (actualPage-1)*commands.ModelPageSize + i + 1
		meta := m.Meta()
		row := fmt.Sprintf("`%d.` `%s`", rowNum, m.ID)
		if meta != "" {
			row += " — " + meta
		}
		mark := ""
		if adapterKind+"/"+providerID+"/"+m.ID == currentRef {
			mark += " ✓"
		}
		if favSet[adapterKind+"/"+providerID+"/"+m.ID] {
			mark += " ⭐"
		}
		sb.WriteString(row + mark + "\n")
		ref := adapterKind + "/" + providerID + "/" + m.ID
		useBtns = append(useBtns, pageBtn{
			label: "Use " + m.ID, action: ButtonActionCommand, extra: "model use " + ref,
		})
		favLabel := "☆"
		if favSet[ref] {
			favLabel = "★"
		}
		favBtns = append(favBtns, pageBtn{
			label: favLabel + " " + m.ID, action: ButtonActionCommand, extra: "model fav " + ref,
		})
	}
	all := make([]pageBtn, 0, len(useBtns)+len(favBtns)+2)
	all = append(all, useBtns...)
	all = append(all, favBtns...)
	// Nav buttons always survive the cap.
	var nav []pageBtn
	if pages > 1 {
		if actualPage > 1 {
			nav = append(nav, pageBtn{
				label: "◀ Prev", action: ButtonActionCommand,
				extra: "model list " + adapterKind + "/" + providerID + " " + filterToken(filter) + " #" + strconv.Itoa(actualPage-1),
			})
		}
		if actualPage < pages {
			nav = append(nav, pageBtn{
				label: "Next ▶", action: ButtonActionCommand,
				extra: "model list " + adapterKind + "/" + providerID + " " + filterToken(filter) + " #" + strconv.Itoa(actualPage+1),
			})
		}
	}
	room := maxModelButtons - len(nav)
	if room < 0 {
		room = 0
	}
	all = append(all[:minInt(room, len(all))], nav...)
	return strings.TrimRight(sb.String(), "\n"), all
}

// filterToken renders the filter for a nav button's Extra (empty → no token).
func filterToken(filter string) string {
	if strings.TrimSpace(filter) == "" {
		return ""
	}
	return filter
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// favRefsOf renders the link favourites for the async edit.
func favRefsOf(c *cmdCtx) map[string]bool {
	out := map[string]bool{}
	for _, f := range c.link.FavouriteModelRefs {
		out[f] = true
	}
	return out
}

// modelUsage is the /model usage line.
func modelUsage() string {
	spec, _ := commands.Lookup(commands.CmdModel)
	return "Usage: " + spec.Usage
}

// topThree returns up to 3 model ids closest to q (case-insensitive edit distance).
func topThree(q string, ids []string) []string {
	tol := len(q)/2 + 2
	type hit struct {
		id string
		d  int
	}
	var hits []hit
	for _, id := range ids {
		d := levenshteinFold(strings.ToLower(q), strings.ToLower(id))
		if d <= tol {
			hits = append(hits, hit{id, d})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].d < hits[j].d })
	out := make([]string, 0, 3)
	for i, h := range hits {
		if i == 3 {
			break
		}
		out = append(out, h.id)
	}
	return out
}

func levenshteinFold(a, b string) int {
	if a == b {
		return 0
	}
	ra, rb := []rune(a), []rune(b)
	la, lb := len(ra), len(rb)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = minInt3(minInt(cur[j-1]+1, prev[j]+1), prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[lb]
}

func minInt3(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func containsStr(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// modelShortLabel renders the model part of a ref for button labels.
func modelShortLabel(ref string) string {
	parsed, err := adapter.ParseModelRef(ref, nil)
	if err != nil || parsed.Model == "" {
		return ref
	}
	return parsed.Model
}