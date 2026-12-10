import { createRoute, useNavigate } from "@tanstack/react-router";
import {
  memo,
  useState,
  useCallback,
  useRef,
  useEffect,
  useMemo,
  type MutableRefObject,
  type ReactNode,
} from "react";
import {
  Plus,
  Trash2,
  Paperclip,
  Mic,
  Minimize2,
  Loader2,
  Square,
  RefreshCw,
  Pencil,
  FolderPlus,
  ChevronRight,
  GripVertical,
  MessageSquare,
  PanelRight,
  PanelRightClose,
  History,
  Sparkles,
  Search,
  X,
} from "lucide-react";

import { Link } from "@tanstack/react-router";
import { Route as rootRoute } from "@/routes/__root";

import { useQueryClient } from "@tanstack/react-query";
import { AskModelChip } from "@/components/AskModelChip";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { LiveDuration } from "@/components/ui/live-duration";
import { ModeIcon } from "@/components/ui/ModeIcon";
import { ModeToggle } from "@/components/ui/mode-toggle";
import { FullsendToggle } from "@/components/ui/fullsend-toggle";
import { useAskMetricsLive, useAskSpeedLive } from "@/lib/ask-metrics";
import { AskSpeedStats } from "@/components/AskSpeedStats";
import { cn } from "@/lib/utils";
import { ProjectScopeSelect } from "@/components/conversations/ProjectScopeSelect";
import {
  ALL_PROJECTS,
  activeConversationFullsend,
  categoriesForScope,
  composerProjectChoices,
  composerProjectForView,
  filterConversationsByScope,
  filterConversationsBySearch,
  conversationDisplayTitle,
  resolveRememberedScope,
  scopeLabel,
  scopeOptions,
  type ScopeOption,
} from "@/lib/conversationProjects";
import { conversationModeLabel, conversationModeMeta } from "@/lib/conversationModes";
import { runningConvIds } from "@/lib/ask-running";
import { filterByQuery } from "@/lib/transcript-search";
import { extrapolateServerTime } from "@/lib/ask-verbs";
import {
  activityLineAnnouncement,
  activityLineFor,
  type ActivityLineInput,
} from "@/lib/ask-activity-notice";
import { transcriptPollMs } from "@/lib/ask-transcript-poll";
import { toolCallsFromMessages, type CountableMessage } from "@/lib/ask-tool-summary";
import { durableToolRows, toolRowKey } from "@/lib/ask-tool-rows";
import { ToolCard } from "@/components/chat/ToolCard";
import { useRailWidth } from "@/lib/diff/useRailWidth";
import {
  useListConversations,
  useCreateConversation,
  useDeleteConversation,
  useUpdateConversationTitle,
  useListMessages,
  usePendingAsks,
  useGetConversation,
  useAbortConversationTurn,
  useSetConversationMode,
  useSetConversationModel,
  useSetConversationFullsend,
  useSetConversationProject,
  useCompactConversation,
  useDeleteConversationMessage,
  askKeys,
} from "@/api/askOrchicon";
import { useGetSettings } from "@/api/settings";
import { askOrchiconClient } from "@/api/clients";
import { useToast, useToastStore } from "@/components/ui/toast";
import { MessageActions } from "@/components/ask/MessageActions";
import { MessageAction, modeForAction, restoresComposer, type MessageActionValue } from "@/lib/ask-message-actions";
import { COMPACT_COMMAND, parseComposerCommand } from "@/lib/composer-command";
import {
  interjectStreamState,
  shouldSendLockGuard,
  turnStartedStreamState,
} from "@/lib/ask-composer-send";
import { bubbleKindFor } from "@/lib/ask-bubble";
import {
  anchorLiveReply,
  dropSupersededMirror,
  hasLiveTextItems,
  liveBlockAt,
  mirrorRowProseLifted,
  orderInjectedBeforeReply,
} from "@/lib/ask-live-merge";
import {
  groupStreamItems,
  nextChunkKey,
  type StreamItem,
} from "@/lib/ask-stream-group";
import { ConversationMode } from "@/api/gen/orchicon/api/v1/ask_orchicon_pb";
import {
  PermissionChoice,
  type PermissionAsk,
} from "@/api/gen/orchicon/api/v1/ask_orchicon_service_pb";
import type {
  ChatMessage,
  Conversation,
} from "@/api/gen/orchicon/api/v1/ask_orchicon_pb";
import { AttachmentInput } from "@/api/gen/orchicon/api/v1/ask_orchicon_pb";
import {
  UserBubble,
  AssistantBubble,
  ErrorBubble,
  ReasoningBubble,
  NoticeBubble,
  ChatScrollContainer,
  ActivityLine,
  TranscriptSearchBar,
} from "@/components/chat";
import { useCategoryPreferences, getItemsForCategory } from "@/lib/category-store";
import {
  AskCard,
  isAskUserToolCall,
  askIsAnswered,
  pickAskCall,
  parseAskUserArgs,
} from "@/components/ask/AskCard";
import { ConsentAskCard } from "@/components/ask/AskCard";
import {
  applyAskChunk,
  askCardPlan,
  interleave,
  settleFromLedger,
  outcomeFromChoice,
  outcomeFromWire,
  pendingFor,
  resolveAsk,
  type AskItem,
} from "@/lib/ask-consent";
import { SessionGrants } from "@/components/ask/SessionGrants";
import { ConversationScopeDisclosure } from "@/components/ask/ConversationScopeDisclosure";
import { CreateCategoryDialog } from "@/components/CreateCategoryDialog";
import { DiffSidebar, type DiffTab } from "@/components/diffs/DiffSidebar";
import { ActivityBar } from "@/components/workbench/ActivityBar";
import { PaneSeparator, WorkspacePane } from "@/components/workbench/WorkspacePane";
import {
  PANE_LABELS,
  SEPARATOR_PX,
  claimDesignerAutoOpen,
  effectiveWidths,
  fillPane,
  maxWidthFor,
  minWidthFor,
  resizeTarget,
  separatorPairs,
  showPaneAction,
  visiblePanes,
  type PaneId,
  type SeparatorPair,
} from "@/components/workbench/workspaceLayout";
import { useWorkspaceLayout } from "@/components/workbench/useWorkspaceLayout";
import { DesignerCanvas } from "@/components/designer/DesignerCanvas";
import {
  MarkdownProjectContext,
  type MarkdownProjectValue,
} from "@/components/markdownProjectContext";
import { useIsNarrow } from "@/lib/diff/useIsNarrow";
import { conversationArtifactUrl, type LineRange } from "@/lib/projectLinks";
import { useDesignerAutoOpen } from "@/components/designer/useDesignerAutoOpen";
import { assetKey, type DesignerAsset } from "@/lib/designer/asset";
import { baseName, designerKindFor } from "@/lib/designer/assetKind";
import {
  FILE_RAIL_ARIA_KEYSHORTCUTS,
  FILE_RAIL_CHORD_HINT,
  FileRail,
  isFileRailChord,
  type FileRailTab,
} from "@/components/files";
import { answeredTurnToAttach } from "@/lib/ask-reply-attach";
import { usePersistentState } from "@/lib/diff/usePersistentState";
import {
  DndContext,
  DragOverlay,
  PointerSensor,
  pointerWithin,
  useSensor,
  useSensors,
  type DragEndEvent,
  type DragOverEvent,
} from "@dnd-kit/core";
import { useDroppable } from "@dnd-kit/core";
import { useListProjects } from "@/api/projects";
import { useDraggable } from "@dnd-kit/core";
import { SortableContext, verticalListSortingStrategy } from "@dnd-kit/sortable";

export const Route = createRoute({
  getParentRoute: () => rootRoute,
  path: "/ask-orchicon",
  validateSearch: (search: Record<string, unknown>) => ({
    conversationId: (search.conversationId as string | undefined) ?? null,
  }),
  component: AskOrchiconPage,
});

// --- clipboard helper (strict superset of inline navigator.clipboard?.writeText patterns) ---
function copyTextToClipboard(text: string): void {
  navigator.clipboard?.writeText(text).catch(() => {});
}

// --- streaming item type (extracted: @/lib/ask-stream-group) ---
// groupStreamItems coalesces only CONSECUTIVE same-kind chunks so
// interleaved text/reasoning arrivals render in arrival order.

// Per-conversation streaming state. Each conversation keeps its own
// in-flight turn so navigating away and back never drops the Stop button
// or the growing reasoning bubble, and isStreaming stays true for the
// conversation that is actually still processing (which also blocks a
// duplicate send instead of hitting the server's "already one processing").
interface ConvStream {
  isStreaming: boolean;
  isThinking: boolean;
  // reconnecting marks an ACKED turn whose ChatStream socket dropped — the
  // detached collector keeps running server-side, so the slot stays attached
  // (Stop + interject remain) and completion is resolved via the poll.
  reconnecting: boolean;
  // turnProgressing is the server-confirmed "still genuinely working" signal
  // (Conversation.turn_progressing) captured when a refresh re-attaches the
  // reconnecting slot. True => show "still working…"; false (while reconnecting)
  // => the turn is stalled/wedged, so show an accurate "stalled" state instead
  // of the misleading "connection lost — still working".
  turnProgressing: boolean;
  // serverTimeMs is the SERVER's clock as last heard (Heartbeat.server_time_unix_ms), and
  // serverTimeRecvAt is the LOCAL instant it arrived. Together they index the rotating activity
  // verb (see @/lib/ask-verbs): the word is a pure function of server time, so two clients draw the
  // same word with no shared state and no new RPC — and because only the DELTA since our own receipt
  // is added, a skewed local clock never changes the word. null means "no heartbeat yet": the render
  // falls back to the list's first word rather than to an empty line.
  //
  // BOTH heartbeat arms must feed this — the dispatch stream and the re-dialled watch stream. A
  // watcher that re-attached mid-turn is the client LEAST likely to be holding a stamp.
  serverTimeMs: number | null;
  serverTimeRecvAt: number | null;
  optimisticUserMsg: string | null;
  pendingReplyId: string | null;
  // sentText is the message text captured at send time, held in-memory so the
  // completion effect can copy it to the clipboard if the turn is ACKED but
  // the reply later fails. Cleared on completion (success or failure) — it is
  // not a persisted draft, so it never resurrects into the composer.
  sentText: string | null;
  items: StreamItem[];
  // asks are the consent cards this conversation has seen, PENDING OR SETTLED.
  // They live OUTSIDE `items` on purpose: `items` is emptied by every
  // turn-lifecycle updater, and the outcome of an ask must stay in the
  // transcript (an operator scrolling back must see that a grant was given and
  // what it covered). Nothing in this file clears `asks` except switching
  // conversation, which is per-slot anyway.
  asks: AskItem[];
}

/**
 * One block of the transcript flow a consent card is interleaved into.
 *
 * A message carries the server's createdAt; the optimistic echo carries the
 * moment it was sent. Both are epoch ms, which is the unit the interleave sorts
 * by — and the unit an AskItem now carries too, so a card, a message and an echo
 * are ordered by the same clock rather than by where they happened to be
 * rendered.
 */
type TranscriptBlock =
  | { kind: "message"; at: number; message: ChatMessage }
  | { kind: "optimistic"; at: number; text: string };

/**
 * One slot in the interleaved transcript: a message/echo block or a consent card.
 * It mirrors the element type interleave returns.
 */
type TranscriptSlot = {
  seq: number;
  at: number;
  block: TranscriptBlock | AskItem;
  isAsk: boolean;
};

/**
 * slotSearchText is the text an interleaved slot is searched over. A consent card
 * is not a message, so it carries no searchable text — such slots are RETAINED by
 * the filter's keep predicate (below) rather than matched, so a search can never
 * hide a pending approval.
 */
function slotSearchText(slot: TranscriptSlot): string {
  if (slot.isAsk) return "";
  const block = slot.block as TranscriptBlock;
  if (block.kind === "optimistic") return block.text;
  // Reasoning is part of what the operator can see on screen (a live turn now draws it as a real transcript
  // block, see liveBlocks), so a find that skips it would report "No matches" over visible text — the same
  // defect the live text had before it was made searchable.
  const reasoning = block.message.reasoning ?? [];
  return reasoning.length > 0
    ? `${block.message.content}\n${reasoning.join("\n")}`
    : block.message.content;
}
const EMPTY_STREAM: ConvStream = {
  isStreaming: false,
  isThinking: false,
  reconnecting: false,
  turnProgressing: false,
  serverTimeMs: null,
  serverTimeRecvAt: null,
  optimisticUserMsg: null,
  pendingReplyId: null,
  sentText: null,
  items: [],
  asks: [],
};

// Coalesce consecutive same-kind/same-phase text or reasoning chunks in O(1) at
// the tail instead of growing `items` to thousands of per-token entries per turn.
// Preserves the first chunk's key and arrival timestamp so React keys and bubble
// timestamps remain stable across chunks.
function appendStreamItem(
  prevItems: StreamItem[],
  kind: "text" | "reasoning",
  content: string,
  key: string,
): StreamItem[] {
  const last = prevItems[prevItems.length - 1];
  if (last && last.kind === kind && last.phase === "p-0") {
    const next = prevItems.slice();
    next[next.length - 1] = { ...last, text: last.text + content };
    return next;
  }
  return [...prevItems, { kind, text: content, at: Date.now(), key, phase: "p-0" }];
}

// THERE IS NO LAST-RESORT MODEL, because every candidate was a lie.
//
// This mirrored the server's old hardcoded fallback, `opencode/deepseek-v4-flash-free`, and the
// operator reported what it actually did:
//
//	conversation session send: orchicon bridge: start Ask turn: provider status 403 403 Forbidden:
//	{"type":"error","error":{"type":"FreeTierError","message":"OpenCode's free tier can only be used
//	from within OpenCode. Download it at https://opencode.ai and keep building."}}
//
// The ref was a legacy 2-segment one (so it INFERS the opencode adapter, which a fresh install has no
// binary for) naming a FREE-TIER-ONLY model (which opencode gates on the request coming from inside
// its own client — the native adapter is refused too, since it calls the same endpoints with the same
// key). Both halves are unfixable without the opencode binary, so inventing a model here could only
// ever produce an error the operator cannot act on.
//
// The server now REFUSES such a turn with a FailedPrecondition naming the setting to fix (see
// askorchicon/chat.go). The UI shows "no model configured" — a true, fixable statement — instead of a
// model name that cannot dispatch.
const NO_MODEL_CONFIGURED_LABEL = "no model configured";

// Ticks Date.now() every `intervalMs` while truthy, frozen otherwise. Used to
// render live "last activity Ns ago" elapsed time in the reconnecting banner
// without running a timer (and re-rendering the tree) when nothing needs it.
function useNow(intervalMs: number | false): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!intervalMs) return;
    const tick = () => {
      if (typeof document !== "undefined" && document.visibilityState === "hidden") return;
      setNow(Date.now());
    };
    const t = window.setInterval(tick, intervalMs);
    const onVis = () => {
      if (typeof document !== "undefined" && document.visibilityState === "visible") {
        setNow(Date.now());
      }
    };
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", onVis);
    }
    return () => {
      window.clearInterval(t);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", onVis);
      }
    };
  }, [intervalMs]);
  return now;
}

// "12s" / "3m 05s" / "1h 12m" — elapsed-time label for the activity ticker.
function formatElapsed(totalSecs: number): string {
  const s = Math.max(0, Math.floor(totalSecs));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${String(s % 60).padStart(2, "0")}s`;
  const h = Math.floor(m / 60);
  return `${h}h ${String(m % 60).padStart(2, "0")}m`;
}

function AskOrchiconPage() {
  const search = Route.useSearch() as { conversationId: string | null };
  const navigate = useNavigate();
  const activeConvId = search.conversationId ?? null;
  const setActiveConvId = useCallback(
    (id: string | null) => {
      navigate({
        to: "/ask-orchicon",
        search: { conversationId: id ?? undefined } as never,
      });
    },
    [navigate],
  );
  const toast = useToast();
  // Mode state — defaults to BRAINSTORM; synced from activeConv when available.
  const [localMode, setLocalMode] = useState<ConversationMode>(
    ConversationMode.BRAINSTORM,
  );

  // THE PROJECT A NOT-YET-CREATED CONVERSATION WILL BE CREATED IN, chosen from the composer.
  //
  // THE GAP THIS CLOSES. The GUI had NO way to set a conversation's project at creation: the only
  // control was the rail's per-row "move to project", which is reachable only AFTER the chat exists.
  // So a conversation you meant to file in a workspace was born unassigned, and filing it happened as
  // a second, separate action — which is exactly the sequence the operator described ("you have to
  // chat first, then go over and change it in the drop down once it's in the rail").
  //
  // The TUI does not have this problem because it INFERS the workspace from the directory it was
  // launched in. That inference is not something this client can port faithfully — it has no launch
  // directory — but choosing it explicitly at the point of use is the same power, and it is how the
  // MODE already works on this row (see localMode above): held here before a conversation exists,
  // handed to the create call, retargeted directly once there is a row to write to.
  //
  // Empty means "not chosen yet", which falls back to the rail's scope (scopeProjectId) so the
  // composer can never silently disagree with the workspace the sidebar is showing.
  const [composerProjectId, setComposerProjectId] = useState<string | null>(null);

  // The model a NOT-YET-CREATED conversation will be created with. The chat box
  // shows an "Ask Orchicon Anything..." hero before any conversation exists, and
  // the operator must be able to choose the model THERE too — so with no
  // conversation open the choice is held here and handed to createConversation,
  // rather than being lost (there is no conversation row to write it to yet).
  // Once a conversation exists it is retargeted directly and this is unused.
  const [pendingModel, setPendingModel] = useState("");

  // Live streaming state keyed by conversation id.
  const [streams, setStreams] = useState<Record<string, ConvStream>>({});

  // Per-conversation dispatch generation. Each send/interject bumps it; a
  // stream's fail() only owns the slot while its generation is current. This
  // stops a superseded (older) turn's socket-drop from tearing down the
  // interject turn that replaced it — the classic stale-closure hazard once
  // two streams can overlap for a conversation.
  const dispatchGenRef = useRef<Record<string, number>>({});
  // restoredWatchRef marks a conversation whose slot was RESTORED by the
  // re-attach effect (rather than dispatched locally), so the watch re-dial
  // runs for exactly that case and never double-dials a turn we dispatched.
  const restoredWatchRef = useRef<Record<string, boolean>>({});

  // Per-conversation monotonic chunk sequence. Live TextChunk/Reasoning
  // chunks are keyed `st-<seq>` / `sr-<seq>` (never Math.random()) so
  // React reconciliation never reshuffles bubbles on re-render.
  const chunkSeqRef = useRef<Record<string, number>>({});

  // Per-conversation "a local runStream is actively iterating" flag. The
  // completion effect must NOT finalize (clear) a stream slot while the local
  // stream is still delivering chunks — otherwise it clears on every poll and
  // the restore effect re-arms it, making the Stop button flicker continuously
  // and unclickable. Set true while runStream's for-await runs, false after.
  const liveStreamRef = useRef<Record<string, boolean>>({});
  // Live mirror of `streams` so visibility/unmount handlers can inspect active
  // slots without re-subscribing listeners on every incoming chunk.
  const streamsRef = useRef<Record<string, ConvStream>>(streams);
  streamsRef.current = streams;
  // Per-conversation AbortController for WatchTurnStream / ChatStream /
  // InterjectConversationTurn sockets so unmount, stop, and tab-hide actually
  // release the underlying HTTP connection instead of leaking browser slots.
  const streamAbortRef = useRef<Record<string, AbortController>>({});
  const streamAckedRef = useRef<Record<string, boolean>>({});
  const hiddenPauseRef = useRef(false);
  // Per-conversation sent text, mirrored out of the stream slot so the
  // completion effect can copy it on reply-failure without depending on
  // `streams` (which changes on every chunk and would re-run the effect).
  const sentTextRef = useRef<Record<string, string>>({});

  // A reply-failure restore signal: when the completion effect detects a turn
  // that was acked but whose reply errored, it sets this so the active
  // ChatInputField puts the sent text back in the box. token changes each time
  // so a repeated failure re-triggers the restore.
  const [restoreDraft, setRestoreDraft] = useState<{
    convId: string;
    text: string;
    token: number;
  } | null>(null);

  // Conversation-list poll cadence: 3s while ANY conversation has a running
  // turn (so running indicators + Stop affordances stay live across tabs and
  // devices), false when nothing is running — no idle network churn. The
  // effect that updates it lives below with the conversations query.
  const [listPollMs, setListPollMs] = useState<number | false>(false);

  // Conversation rename state
  const [renamingConvId, setRenamingConvId] = useState<string | null>(null);
  const [renameValue, setRenameValue] = useState("");
  const renameInputRef = useRef<HTMLInputElement>(null);

  // Folder dialog state
  const [folderDialogOpen, setFolderDialogOpen] = useState(false);
  const [renamingFolderId, setRenamingFolderId] = useState<string | null>(null);
  const [folderRenameValue, setFolderRenameValue] = useState("");
  const folderRenameInputRef = useRef<HTMLInputElement>(null);

  // Drag-and-drop state
  const [activeDragId, setActiveDragId] = useState<string | null>(null);
  const [overFolderId, setOverFolderId] = useState<string | null>(null);

  // Category preferences for conversations (seed into Software Development once)
  const convPrefs = useCategoryPreferences("conversations");

  // Diff sidebar state — persisted per page so it survives navigation within
  // the session (per acceptance criteria). Closed is the default for
  // first-time users (usePersistentState reads the localStorage default).
  // ---- THE TWO PANES' OWN STATE ------------------------------------------
  //
  // These survived the rail merge because the PANES did not: the Diffs pane still
  // remembers its sub-tab and selected path, and the Files pane still remembers
  // its tree/file tab and selection. What went away is the two rails' own open
  // flags and their two widths — one rail now, one open flag, one width (below).
  const [diffTab, setDiffTab] = usePersistentState<DiffTab>("ask-orchicon:tab", "diff");
  const [diffPath, setDiffPath] = usePersistentState("ask-orchicon:selectedPath", "");
  // `workspaceRowRef` is the flex row the five panes live in; every separator clamps against
  // that row's MEASURED width, so no pane can squeeze a neighbour out of sight.
  const workspaceRowRef = useRef<HTMLDivElement>(null);

  const [fileTab, setFileTab] = usePersistentState<FileRailTab>("ask-orchicon:fileTab", "tree");
  const [filePath, setFilePath] = usePersistentState("ask-orchicon:fileSelectedPath", "");
  const [fileProjectId, setFileProjectId] = usePersistentState("ask-orchicon:fileProjectId", "");
  const [activityBarCollapsed, setActivityBarCollapsed] = usePersistentState(
    "ask-orchicon:activityBarCollapsed",
    false,
  );
  const [draggingPaneId, setDraggingPaneId] = useState<PaneId | null>(null);
  const [dragOverPaneId, setDragOverPaneId] = useState<PaneId | null>(null);

  const [mobileSheetOpen, setMobileSheetOpen] = useState(false);
  const mobileTriggerRef = useRef<HTMLButtonElement | null>(null);
  const lastMobileTriggerRef = useRef<HTMLButtonElement | null>(null);
  const openMobileSheet = useCallback(() => {
    lastMobileTriggerRef.current = mobileTriggerRef.current;
    setMobileSheetOpen(true);
  }, []);
  const closeMobileSheet = useCallback(() => {
    setMobileSheetOpen(false);
    requestAnimationFrame(() => {
      (lastMobileTriggerRef.current ?? mobileTriggerRef.current)?.focus();
    });
  }, []);
  useEffect(() => {
    if (!mobileSheetOpen) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setMobileSheetOpen(false);
        requestAnimationFrame(() => {
          (lastMobileTriggerRef.current ?? mobileTriggerRef.current)?.focus();
        });
      }
    };
    document.addEventListener("keydown", onKeyDown);
    const prev = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    return () => {
      document.removeEventListener("keydown", onKeyDown);
      document.body.style.overflow = prev;
    };
  }, [mobileSheetOpen]);

  // Update one conversation's stream slot with a functional updater so
  // async chunk handlers never read stale state (append via the previous
  // value, not a captured `streams`).
  const setStream = useCallback(
    (convId: string, updater: (prev: ConvStream) => ConvStream) => {
      setStreams((prev) => ({
        ...prev,
        [convId]: updater(prev[convId] ?? EMPTY_STREAM),
      }));
    },
    [],
  );

  // applyAsk folds a streamed PermissionAsk into its conversation's transcript.
  // Deduped by ask id (the live socket and the re-dialled watch socket can both
  // deliver it), and never resurrected once settled.
  const applyAsk = useCallback(
    (convId: string, ask: PermissionAsk) => {
      setStream(convId, (prev) => ({ ...prev, asks: applyAskChunk(prev.asks, ask) }));
    },
    [setStream],
  );

  // The ACTIVE conversation's derived streaming state.
  const activeStream = activeConvId ? streams[activeConvId] : undefined;
  const isStreaming = activeStream?.isStreaming ?? false;
  const isThinking = activeStream?.isThinking ?? false;
  const reconnecting = activeStream?.reconnecting ?? false;
  const turnProgressing = activeStream?.turnProgressing ?? false;
  const optimisticUserMsg = activeStream?.optimisticUserMsg ?? null;
  const pendingReplyId = activeStream?.pendingReplyId ?? null;
  const streamItems = activeStream?.items ?? [];

  // Group streaming items into coalesced bubbles.
  //
  // DECLARED HERE, ABOVE ITS FIRST CONSUMER, and the move is load-bearing: the transcript builder
  // below needs it to decide whether the live stream is already drawing the running reply (see
  // lib/ask-live-merge), and this file's own rule is that a `const` used above its declaration is a
  // TDZ error the production build rejects (the same reason `messages` and the turn union were
  // moved up). It depends on nothing but `streamItems`, which is the line above.
  const groupedStream = useMemo(
    () => groupStreamItems(streamItems),
    [streamItems],
  );

  // THE TURN'S IN-FLIGHT UNION IS DECLARED HERE, ABOVE ITS FIRST CONSUMER, and the move is a
  // pure reordering: `listPollMs` is already in scope (state, declared with the other list-poll
  // state), and nothing between here and their old site read `conversations`/`activeConv`. TWO
  // consumers now need it — the transcript's refetch cadence immediately below, and the activity
  // line's ticker further down — and this file's own rule is that a `const` used above its
  // declaration is a TDZ error the production build rejects (see the note on `messages`).
  const { data: conversations, isLoading: convsLoading } =
    useListConversations({
      // Poll while ANY conversation has a running turn so the sidebar's
      // running indicators + Stop buttons stay live across tabs and devices
      // (a turn started elsewhere appears within a few seconds), and stop
      // polling once everything settles — no idle network churn.
      refetchInterval: listPollMs,
    });
  const { data: activeConv } = useGetConversation(activeConvId ?? "");

  // Server-reported turn state for the ACTIVE conversation, freshest source
  // first. The conversations list polls every 3s while any turn is running;
  // GetConversation is fetched once per conversation, so it only fills gaps
  // before the first poll lands.
  const serverTurnInFlight =
    conversations?.find((c) => c.id === activeConvId)?.turnInFlight ??
    activeConv?.turnInFlight ??
    false;
  // A TURN IS IN FLIGHT FOR THIS CONVERSATION — EITHER HALF, and both are load-bearing:
  // `isStreaming` is this client's own live slot (which supplies the local age), and
  // `serverTurnInFlight` covers a turn this client is not streaming (started in another tab, or a
  // slot lost on reload). The same union gates the TUI's status line (internal/tui/app.go
  // transcriptStatusLine: `IsStreaming(conv) || turnInFlight(conv)`), and keying it to the slot
  // alone was the contradiction the operator reported: "After the initial 'Orchicon is
  // thinking...', streaming started and the 'Orchicon is thinking...' went away and never came
  // back." This is the whole regression fix — the activity line is gated on the TURN, not on
  // "before the first token".
  const turnInFlight = isStreaming || serverTurnInFlight;

  // MESSAGES IS DECLARED BEFORE ITS CONSUMERS. `transcriptBlocks` below reads it,
  // and a `const` used above its declaration is a TDZ error the production build
  // (`tsc -b`) rejects even though a loose `--noEmit` pass did not — which is how
  // it reached a release build.
  const { data: messages, isLoading: msgsLoading } = useListMessages(
    activeConvId ?? "",
    // THE CADENCE FOLLOWS THE TURN, NOT THIS CLIENT'S STREAM SLOT. Gated on `isStreaming`
    // alone, a turn this client is not streaming — started in the TUI or another tab, or lost to
    // a reload — left this page frozen at whatever it held on load while the line's ticker kept
    // running: "the timer that shows when the last call occurred just continues counting up and
    // never resets on the next newest call". The ledger cannot refresh itself; the poll is the
    // whole mechanism. See lib/ask-transcript-poll.ts.
    { refetchInterval: transcriptPollMs(turnInFlight) },
  );

  // THE SERVER'S TRUTH SETTLES THE CARD, not only the live stream event.
  //
  // A `PermissionAskResolved` event reaches only a client watching the turn at that moment, so
  // answering in the TUI left a card up in the GUI, in a second tab, and after a reload — which
  // is why fixing it in the stream kept "working" and kept coming back. The operator's rule is
  // the right one: "the truth should be set server side and update all clients when a response
  // is seen whether it's TUI, GUI, separate tabs/browsers."
  //
  // The server writes every consent decision into the turn's ledger as a `permission.<verdict>`
  // record whose ID is the ASK ID, and the ledger is persisted with the assistant message. So
  // the transcript IS the truth, it survives a restart, and every client already fetches it. Any
  // card whose ask appears there resolved is settled here — on load, on every poll, in every tab.
  useEffect(() => {
    if (!activeConvId || !messages || messages.length === 0) return;
    const current = streams[activeConvId]?.asks;
    if (!current || current.length === 0) return;
    // untouched when there is nothing to settle, so this never churns state or re-renders.
    if (settleFromLedger(current, messages) === current) return;
    setStream(activeConvId, (prev) => ({ ...prev, asks: settleFromLedger(prev.asks, messages) }));
  }, [activeConvId, messages, streams, setStream]);

  // DISCOVERY, beside the ledger settle above. The ledger can retire a card but can
  // never reveal an open one (it records outcomes, not open asks), so this asks the
  // server directly — the same call the TUI makes on attach and re-attach.
  //
  // It is the half that makes the GUI robust rather than merely lucky: today it
  // usually holds a watch socket, so it usually receives the live arm. "Usually" is
  // what the operator caught, from the other side — the TUI appeared stalled while
  // this client was quietly displaying the waiting card. Both clients now reconcile
  // against the server's pending set, so neither depends on having caught an event.
  // GATED ON THE TURN UNION, not on this client's stream slot. A card can be raised by a turn this client
  // never streamed (started in the TUI or another tab, or one whose socket dropped), which is precisely the
  // case the discovery read exists for — gating it on our own slot would leave it asleep in that case, i.e.
  // broken in exactly the situation it is needed. `turnInFlight` is declared above.
  const { data: pendingAsks } = usePendingAsks(activeConvId ?? "", {
    refetchInterval: transcriptPollMs(turnInFlight),
  });
  useEffect(() => {
    if (!activeConvId || !pendingAsks || pendingAsks.length === 0) return;
    // Through the SAME fold the wire arm uses, so a card delivered both ways is drawn
    // once (applyAskChunk dedupes by ask id) and renders identically either way.
    for (const ask of pendingAsks) {
      // The message is the SAME proto type the stream arm delivers, so it is folded in
      // unchanged — no reshaping, which is what keeps a discovered card identical to a
      // streamed one. Only a producer that omitted the conversation id is corrected.
      if (!ask.conversationId) ask.conversationId = activeConvId;
      applyAsk(activeConvId, ask);
    }
  }, [activeConvId, pendingAsks, applyAsk]);

  // transcriptBlocks is the message flow the cards are interleaved into. The
  // optimistic echo is only included while the durable view has not caught up
  // with it (the same rule the old inline render used), so it cannot double.
  const showOptimistic =
    !!optimisticUserMsg &&
    !messages?.some((m) => m.content === optimisticUserMsg && m.role === "user");
  // THE RUNNING REPLY ARRIVES TWICE, so exactly ONE copy is drawn. The server streams it as it is
  // written AND mirrors it into the acked row (so a client with no live stream still sees it).
  // While this client holds live text/reasoning, the live copy is the one that grows and the
  // in-flight row is skipped; with no live items the row is the fallback, and after the turn the
  // live items are cleared and the row (now the complete reply) is the only copy. See
  // lib/ask-live-merge.ts — and note this must hold for BOTH the transcript and the scroll dep
  // below, or the reply is drawn once and counted twice.
  // IN-TRANSCRIPT SEARCH, declared HERE because the supersession decision below reads it. (The filter
  // helpers it feeds are unit-tested in @/lib/transcript-search; the interleaved transcript is built once
  // so the filter and the render cannot disagree about slot order.)
  // RAIL SEARCH — SEPARATE FROM searchQuery, which searches the open TRANSCRIPT. Two different
  // searches over two different things; sharing one box would mean typing a conversation name filtered
  // nothing while highlighting matches inside whichever chat happened to be open.
  const [convSearch, setConvSearch] = useState("");
  // RAIL SELECTION — the bulk-selection set, keyed by conversation id. There is no select MODE: every row
  // always carries a checkbox, so this is simply "what is ticked right now".
  const [convSelected, setConvSelected] = useState<Set<string>>(new Set());
  const [searchQuery, setSearchQuery] = useState("");
  const [activeMatch, setActiveMatch] = useState(0);
  const searchActive = searchQuery.trim() !== "";

  // AND IT MUST ACCOUNT FOR SEARCH. The live items are NOT DRAWN while a search filter is active — the
  // render gates them on `!searchActive` so the view shows only matches — so treating them as "present"
  // would suppress the mirror row while nothing replaced it, and an in-flight reply would DISAPPEAR the
  // moment the operator opened the find box. Measured in a browser: the transcript went to "No matches"
  // with the streamed text still arriving. The supersession rule is about what is ON SCREEN, so it asks
  // whether the live copy is being drawn, not merely whether it exists.
  const hasLive = hasLiveTextItems(groupedStream);
  // AND THE RULE IS THE SAME UNDER SEARCH. An earlier attempt made this false while searching (to keep the
  // mirror row as a fallback) — but the search then had nothing to filter, because the live blocks below
  // were keyed off this value too. Making it unconditional keeps ONE decision: while live text exists it is
  // the copy both DRAWN and SEARCHED; the mirror row is the fallback for a client with no live items.
  const liveItemsPresent = hasLive;
  // groupedStream DOES need to be declared before this use; it is a `const` above (useMemo), and
  // this file's own rule is that a const used above its declaration is a TDZ error the production
  // build rejects.
  // INTERJECTIONS ARE REORDERED BEFORE THE MIRROR IS CHOSEN.
  //
  // An interjected user message is persisted MID-TURN, so its created_at is later than the assistant row
  // that was created when the turn started — which made the operator's message render BELOW the reply it
  // prompted. orderInjectedBeforeReply puts it in front of that reply, where it reads as a chat message the
  // model then answered. Done here, on the durable list, because every transcript consumer (the render, the
  // search blocks and the mirror selection below) reads this one value; reordering later would leave one of
  // them disagreeing.
  // THE LIVE REPLY, AS BLOCKS, STAMPED WITH THE ANCHOR'S IDENTITY.
  //
  // These used to be drawn as a separate section after the whole transcript, which put streaming text BELOW a
  // durable interjection after a refresh (see anchorLiveReply). They now carry the pending reply's id and are
  // merged into the transcript at that anchor, so one ordering serves the render and the search.
  //
  // DECLARED HERE, ABOVE ITS FIRST CONSUMER: this file's own rule is that a `const` used above its declaration
  // is a TDZ error the production build rejects — and `tsc -b` DOES reject it where `tsc --noEmit` does not,
  // which is how this shipped green from a check that was not the one the build runs.
  // REASONING RIDES HERE TOO, and that is a fix rather than a tidy-up.
  //
  // Only text/user chunks were mapped, so a live turn's REASONING had no transcript block at all: it could
  // be drawn only by the trailing live section, which is suppressed the moment the anchor takes. So the
  // reasoning bubble vanished from the middle of a turn — the operator watched it appear, then disappear
  // once the first text chunk arrived — and it could never sit in its proper place relative to the text it
  // preceded. Mapping it into the same anchored list puts reasoning and text in ARRIVAL ORDER at the turn's
  // anchor, which is what "reasoning then the answer" means.
  //
  // It is carried on the message's `reasoning` field (one entry per bubble, boundaries preserved) and an
  // EMPTY content, so MessageBubble draws a ReasoningBubble and no empty assistant shell.
  const liveBlocks = useMemo<TranscriptBlock[]>(
    () =>
      hasLive
        ? groupedStream
            .filter((it) => it.kind === "text" || it.kind === "user" || it.kind === "reasoning")
            .map((it) => ({
              kind: "message" as const,
              at: it.at,
              message: {
                id: `live-${it.key}`,
                role: "assistant",
                content: it.kind === "reasoning" ? "" : it.text,
                ...(it.kind === "reasoning" ? { reasoning: [it.text] } : {}),
              } as ChatMessage,
            }))
        : [],
    [hasLive, groupedStream],
  );

  const durableOrdered = useMemo(
    () =>
      orderInjectedBeforeReply(
        dropSupersededMirror(messages ?? [], pendingReplyId, isStreaming, liveItemsPresent),
      ),
    [messages, pendingReplyId, isStreaming, liveItemsPresent],
  );

  // THE LIVE REPLY TAKES ITS ANCHOR IN THE TRANSCRIPT, not a trailing section (§ anchorLiveReply).
  //
  // It is merged HERE, into the durable order, because every transcript consumer reads this one value — the
  // render, the search blocks and the mirror selection — so merging later would leave one of them disagreeing
  // about where the streaming text sits. The merged blocks carry the anchor row's own position, which is what
  // keeps a streaming reply BELOW an interjection that a refresh made durable.
  const anchored = useMemo(
    () =>
      anchorLiveReply(
        durableOrdered,
        liveBlocks.map((b) => (b as { kind: "message"; message: ChatMessage }).message),
        pendingReplyId,
      ),
    [durableOrdered, liveBlocks, pendingReplyId],
  );
  const durableMessages = anchored.messages;

  // A LIVE-ONLY TURN MUST STILL BE SEARCHABLE.
  //
  // While the mirror row is suppressed in favour of the live stream items, the reply exists in
  // `groupedStream` and NOT in `messages` — but the transcript renders it from `visibleSlots`, which is
  // built from `transcriptBlocks` (the durable messages). So a search during an in-flight turn would find
  // NOTHING: the very text on screen is not among the blocks being filtered. Measured in a browser: an
  // active search reported "No matches" while the reply was visibly streaming.
  //
  // Normalized here rather than suppressed in the search, so the filter sees exactly ONE copy of the text
  // — the same copy the supersession rule chose to draw. A turn whose transcript is complete (no live
  // items) produces an empty list and changes nothing, which is the common case.
  // The live copy as SEARCHABLE blocks, so the text an operator is looking at during an in-flight turn can
  // be found. It exists because the transcript renders `visibleSlots` (built from the durable messages)
  // while the running reply is drawn from `groupedStream` — so on a live turn the visible text is not among
  // the blocks the filter sees, and a search found nothing at all. Measured in a browser: "No matches" while
  // the reply streamed on screen.
  //
  // IT IS EXACTLY ONE COPY. The mirror row is dropped whenever this list is non-empty (the same
  // supersession rule the render uses), so the search never sees the turn twice.
  // THE CARD THAT MUST BE DRAWN AFTER THE LIVE TEXT.
  //
  // The in-flight row carries the recorded ask_user call, and while a reply streams that row sorts BEFORE the
  // live text (it predates it) — so the card, drawn as the last thing inside the row, lands between the row's
  // prose and the live copy. The operator: "the card IS there. However, it's at the top of the text that was
  // sent rather than at the bottom after the text."
  //
  // So it is LIFTED OUT of the row and emitted after the live items, which is where it belongs: the newest
  // thing in the turn, and the thing being asked of the operator. Only while live items exist — with no live
  // stream the row IS the turn (a reload, another tab), and the card draws in its own place.
  const inFlightMsg = useMemo(
    () => durableMessages.find((m) => m.id === pendingReplyId),
    [durableMessages, pendingReplyId],
  );
  const liftedCard = useMemo(
    () => (hasLive && inFlightMsg ? askCardOf(activeConvId ?? "", inFlightMsg) : null),
    [hasLive, inFlightMsg, activeConvId],
  );

  // A LIVE BLOCK HAS NO createdAt, so it must borrow its ANCHOR's clock.
  //
  // The stream carries no timestamp at all (`TextChunk` is `{content}`), so a live block is built with the
  // client's arrival instant and no server createdAt. Deriving `at` from `createdAt` therefore stamped every
  // live block 0 — epoch zero — and interleave sorted the whole in-flight reply to the TOP of the
  // transcript, ABOVE the operator's own message:
  //
  //   "when you are watching the live stream, the reasoning and assistant text is being printed ABOVE the
  //    user message already sent. If you refresh the page, it puts it in the right order"
  //
  // A refresh has no live items, hence no epoch-0 blocks, hence the order that looked right. See
  // liveBlockAt: the live copy takes the anchor row's clock, so its sort key agrees with the position
  // anchorLiveReply already gave it — and a consent card arriving mid-turn is inserted against a truthful
  // time rather than against zero.
  const transcriptBlocks = useMemo<TranscriptBlock[]>(() => {
    const liveAtById = new Map<string, number>();
    for (const b of liveBlocks) {
      if (b.kind === "message") liveAtById.set(b.message.id, b.at);
    }
    const anchorAt = Number(inFlightMsg?.createdAt?.seconds ?? 0) * 1000;

    const blocks: TranscriptBlock[] = [];
    for (const msg of durableMessages) {
      const liveAt = liveAtById.get(msg.id);
      blocks.push({
        kind: "message",
        at:
          liveAt === undefined
            ? Number(msg.createdAt?.seconds ?? 0) * 1000
            : liveBlockAt(anchorAt, liveAt),
        message: msg,
      });
    }
    if (showOptimistic) {
      // Stamped LAST so the echo lands at the end of what has arrived, which is
      // where a just-sent message belongs.
      blocks.push({ kind: "optimistic", at: Date.now(), text: optimisticUserMsg! });
    }
    return blocks;
  }, [durableMessages, liveBlocks, inFlightMsg, showOptimistic, optimisticUserMsg]);

  // IN-TRANSCRIPT SEARCH (acceptance: filter matching messages case-insensitively,
  // show a match count, step with prev/next, an explicit no-match state, and clearing
  // restores the full transcript). The query is local UI state and the filtering is
  // the unit-tested helpers in @/lib/transcript-search — client-side over the
  // already-loaded messages only (no server search, no regex, no persisted history:
  // all out of scope). The interleaved transcript is built ONCE here so the filter
  // and the render cannot disagree about slot order.
  // The live blocks ride along ONLY while a search is active. Without a search the live copy is already
  // painted from `groupedStream` (the render's own live-item map), so adding it here too would draw every
  // streaming reply twice; WITH a search that render is gated off and these blocks are the only way the
  // text the operator is looking at can be searched.
  // AND THE SEARCH MUST NOT SEE A LIFTED PROSE TWICE EITHER. A row whose prose is lifted is still in the
  // transcript (for its card and tool calls), but its text is drawn — and therefore searched — from the
  // live copy. Left in, a live turn would report every match twice and next/prev would step onto the
  // same words in two invisible copies.
  // THE LIVE COPY IS APPENDED ONLY WHEN THE ANCHOR DID NOT PLACE IT.
  //
  // This appended `liveBlocks` unconditionally, which was harmless while the anchor was a separate
  // trailing section — but once anchoring took, `transcriptBlocks` ALREADY contains those same blocks
  // (durableMessages is the anchored list). The search therefore received every streaming bubble twice:
  // each match counted twice, and next/prev stepped onto the same words in two copies, one of which is
  // drawn nowhere. Tied to the same `anchored.inserted` flag the trailing section uses, so there is one
  // copy in the search exactly when there is one copy on screen.
  const searchBlocks = useMemo(
    () =>
      searchActive
        ? [
            ...transcriptBlocks.filter(
              (b) =>
                !(
                  b.kind === "message" &&
                  mirrorRowProseLifted(b.message, pendingReplyId, isStreaming, liveItemsPresent)
                ),
            ),
            ...(anchored.inserted ? [] : liveBlocks),
          ]
        : transcriptBlocks,
    [searchActive, transcriptBlocks, pendingReplyId, isStreaming, liveItemsPresent, anchored.inserted, liveBlocks],
  );

  // AN UNANSWERED QUESTION IS NOT A TRANSCRIPT ENTRY — IT BELONGS AT THE BOTTOM.
  //
  // Cards used to be interleaved by arrival time like any other block, which is right for a SETTLED record
  // ("an operator scrolling back must see that a grant was given and what it covered") and WRONG for an open
  // question. The interleave puts every slot in time order and the live text is rendered AFTER all slots, so a
  // question raised mid-reply was drawn above the very text it was about:
  //
  //   the operator: "The Ask card is on TOP of the text. A question shouldn't come before the information. It
  //   goes information -> Question. It should be at the bottom of the screen."
  //
  // So the two are split by whether the operator still has to act:
  //
  //   PENDING (outcome === null) — drawn LAST, after the live text and after everything else. It is the live
  //     end of the conversation: the turn is parked on it, and it is the one thing being asked of them.
  //   SETTLED — stays interleaved where it happened, because that is history now and history reads in order.
  //
  // When a question is answered it moves to the settled side and takes its place in the timeline, so a
  // scroll-back still shows what was asked and what was chosen.
  const asksAll = activeStream?.asks;
  const { settledAsks, openAsks } = useMemo(() => {
    const settledAsks = (asksAll ?? []).filter((a) => a.outcome !== null);
    const openAsks = (asksAll ?? []).filter((a) => a.outcome === null);
    return { settledAsks, openAsks };
  }, [asksAll]);

  const transcriptSlots = useMemo<TranscriptSlot[]>(
    () => interleave(searchBlocks, settledAsks),
    [searchBlocks, settledAsks],
  );
  const visibleSlots = useMemo(
    () =>
      filterByQuery(
        transcriptSlots,
        searchQuery,
        slotSearchText,
        (slot) => slot.isAsk,
      ),
    [transcriptSlots, searchQuery],
  );
  const searchMatchCount = useMemo(
    () => (searchActive ? visibleSlots.filter((slot) => !slot.isAsk).length : 0),
    [searchActive, visibleSlots],
  );
  // Refs to the rendered match wrappers, so next/prev can bring the current match
  // into the middle of the viewport.
  const searchMatchRefs = useRef<(HTMLDivElement | null)[]>([]);
  useEffect(() => {
    if (!searchActive || searchMatchCount === 0) return;
    searchMatchRefs.current[activeMatch]?.scrollIntoView({
      behavior: "smooth",
      block: "center",
    });
  }, [activeMatch, searchActive, searchMatchCount, searchQuery]);

  // The search field and the composer, so Cmd/Ctrl+F can focus the first and the
  // search's Escape can hand focus back to the second.
  const searchInputRef = useRef<HTMLInputElement>(null);
  const composerInputRef = useRef<HTMLTextAreaElement | null>(null);

  // CMD/CTRL+F IS FIND, NOT THE BROWSER'S. The universal search chord opens THIS
  // conversation's transcript search instead of the browser's native find (the
  // Slack / VS Code convention): preventDefault suppresses the native dialog and we
  // focus the field. This is the route's FIRST modifier chord, so it is handled
  // inline rather than in a chord table. The document Escape listener below returns
  // early on metaKey/ctrlKey, so the two never fight over the chord.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "f" || e.altKey || !(e.metaKey || e.ctrlKey)) return;
      e.preventDefault();
      searchInputRef.current?.focus();
      searchInputRef.current?.select();
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, []);

  const { data: settings } = useGetSettings();

  // THE RAIL'S RUNNING SET IS A UNION OF BOTH HALVES, not the polled field alone. The row used to read
  // `conv.turnInFlight` by itself, so a conversation THIS client is streaming still read as idle until the
  // next list poll caught up — the operator's "the 'running' status on the conversation rail list doesn't
  // always show up on active running conversations." See lib/ask-running.ts for why it is a union (a turn
  // started in the OTHER client has no local slot and must still mark) and not a local-only check.
  const runningIds = useMemo(
    () => runningConvIds(conversations, streams),
    [conversations, streams],
  );

  const turnLastActivityAt =
    conversations?.find((c) => c.id === activeConvId)?.turnLastActivityAt ??
    activeConv?.turnLastActivityAt ??
    null;
  // 1s ticker while the activity verb can advance, the same trick the reconnecting banner uses for
  // its "last activity" line. THE VERB IS ANIMATION, so it needs a repaint between the 15s heartbeats:
  // the word itself is computed from SERVER time (see activityVerb), but `liveNow` supplies only the
  // delta since the last heartbeat, which is what makes it move without a new packet.
  //
  // IT NOW RUNS FOR THE WHOLE TURN, not only while reconnecting or before the first token: `liveNow`
  // is the delta that advances BOTH the rotating verb between the 15s heartbeats AND the line's own
  // silence age. Freezing it the moment content arrived is exactly the bug this task fixes — the line
  // would be correct but motionless.
  const liveNow = useNow(turnInFlight ? 1000 : false);

  // effectiveServerTimeMs is the SERVER's clock, extrapolated to this repaint: the last heartbeat's
  // server_time_unix_ms plus ONLY the delta since we received it (liveNow - serverTimeRecvAt). The delta
  // is what keeps the rotating verb advancing between the 15s heartbeats without a new packet, while a
  // skewed local clock CANCELS OUT of it — only a difference of our own two readings is ever added — so
  // two clients holding the same stamp draw the same word. 0 is the pre-heartbeat sentinel (no stamp
  // yet), which activityVerb turns into the list's first word rather than an empty line. The rule lives
  // in @/lib/ask-verbs so it is unit-testable (both the skew-cancellation and the pre-heartbeat
  // fallback are asserted there) rather than reachable only through this very large route.
  const effectiveServerTimeMs = extrapolateServerTime(
    activeStream?.serverTimeMs ?? null,
    activeStream?.serverTimeRecvAt ?? null,
    liveNow,
  );

  // THE COUNTER IS A PURE RENDER OVER DATA ALREADY IN HAND. The durable ledger of this turn's tool
  // calls arrived on the ListMessages page the transcript was built from — the same page
  // internal/tui/chat/pageToolCalls reads on the Go side — on the poll that is already running (2s
  // while streaming). So the summary costs NO fetch of its own, and ConvStream stays free of summary
  // state. `messages` is used rather than the streamed items on purpose: the stream cannot see a tool
  // call this client did not witness, and the ledger is the server's record.
  const activityToolCalls = useMemo(
    () => toolCallsFromMessages(messages as unknown as CountableMessage[] | undefined),
    [messages],
  );

  // The line's own ref, so the pane width is measured rather than assumed (fitActivityNotice drops
  // the counters before the verb when the pane is narrow). useRailWidth is the repo's one
  // element-width observer; it returns 0 until measured, which activityLineFor treats as unbounded.
  const activityLineRef = useRef<HTMLDivElement>(null);
  const activityLineWidth = useRailWidth(activityLineRef);

  // THE DECISION LIVES IN @/lib/ask-activity-notice, NOT HERE. This route cannot be rendered by the
  // test setup, so logic left inline is logic nothing can assert. Precedence is the TUI's own
  // (transcriptStatusLine: reconnecting › disconnected › escalation › count › verb): reconnecting
  // returns null so the existing connection banner keeps its slot and the counter never claims a
  // liveness the plane cannot deliver.
  const activityLineInput: ActivityLineInput = {
    convId: activeConvId ?? "",
    turnInFlight,
    reconnecting,
    lastActivityMs: turnLastActivityAt ? turnLastActivityAt.toDate().getTime() : null,
    effectiveServerTimeMs,
    nowMs: liveNow,
    toolCalls: activityToolCalls,
    widthPx: activityLineWidth,
    cardPending: pendingFor(streams[activeConvId ?? ""]?.asks).length > 0,
  };
  const activityLine = activityLineFor(activityLineInput);
  const activityAnnouncement =
    activityLine === null ? "" : activityLineAnnouncement(activityLineInput);

  // Keep the conversation-list poll live while any conversation is running
  // and stop it once everything settles (see listPollMs above). The condition
  // is the UNION of local streaming (a turn this page started — the earliest
  // signal, since the server flag only becomes visible once we poll) and the
  // server-reported turn_in_flight (a turn started elsewhere / another tab,
  // discovered on the next poll). Polling from the moment a local turn starts
  // means the sidebar's running dot + Stop button appear immediately, not just
  // after a refresh.
  const anyStreaming = useMemo(
    () => Object.values(streams).some((s) => s.isStreaming),
    [streams],
  );
  useEffect(() => {
    const serverRunning = conversations?.some((c) => c.turnInFlight) ?? false;
    // AND IT KEEPS POLLING WHEN EVERYTHING IS SETTLED, slowly.
    //
    // It used to stop entirely (`: false`), which meant a change made in the OTHER client never arrived: the
    // operator — "if someone sets the mode in the GUI or TUI, it should not matter. It should change for both."
    // There is no conversation-changes stream to subscribe to (the Ask service has List/Get and the per-turn
    // streams, and nothing that broadcasts a mode change), so a slow poll is what makes the two clients agree.
    //
    // 15s at rest syncs cross-client mode/title changes (with instant refetch on
    // window focus) without creating steady multi-tab polling churn.
    setListPollMs(anyStreaming || serverRunning ? 3000 : 15000);
  }, [conversations, anyStreaming]);
  const createConv = useCreateConversation();
  // The tenant's projects, for the scope dropdown. Every project is listed, including ones with no
  // conversations: the count then reads 0, which is how you know a scope is empty before clicking it.
  const { data: projects } = useListProjects();
  const deleteConv = useDeleteConversation();
  const deleteMessage = useDeleteConversationMessage(activeConvId ?? "");
  const updateTitle = useUpdateConversationTitle();
  const abortTurn = useAbortConversationTurn();
  const setMode = useSetConversationMode();
  const setConvModel = useSetConversationModel();
  const setFullsend = useSetConversationFullsend();
  const compactConv = useCompactConversation();
  const qc = useQueryClient();

  // askInFlight disables a card's actions while its reply is in the air, so one
  // decision cannot be sent twice (the server would report the second as
  // expired, which would mislabel an allow as an expiry).
  const [askInFlight, setAskInFlight] = useState<Record<string, boolean>>({});

  // handleAskDecision answers one pending consent ask. The outcome lands in the
  // TRANSCRIPT (the card settles in place) rather than only in the effect, and a
  // reply that did not apply is reported as expired with the server's reason —
  // never a silent nothing. On a transport error the card stays pending so the
  // operator can retry.
  const handleAskDecision = useCallback(
    async (
      convId: string,
      askId: string,
      choice: PermissionChoice,
      /** answer is the operator's words for a QUESTION ask; empty for a permission. */
      answer = "",
    ): Promise<void> => {
      if (askInFlight[askId]) return;
      setAskInFlight((prev) => ({ ...prev, [askId]: true }));
      try {
        // THE REPLY IS BOUNDED, BECAUSE A STUCK ONE DISABLES THE CARD FOR EVER.
        //
        // `askInFlight[askId]` gates the handler (above) and drives each card's `busy` prop, which disables every
        // option button. It is cleared only in the `finally` below — so if the RPC never settles, the entry is
        // never removed, the guard swallows every later click, and the card sits there looking live with buttons
        // that do nothing. A page refresh resets this component's state, which is why refreshing "fixed" it:
        // REPORTED — "clicking an answer sometimes doesn't work unless I first refresh the page."
        //
        // The transport has no timeout of its own, and this RPC starts a conversation turn server-side, so a slow
        // or wedged turn can hold it open indefinitely. A deadline guarantees the finally runs, the card frees
        // itself, and the operator can simply try again.
        const res = await withReplyDeadline(
          askOrchiconClient.replyPermissionAsk({
            conversationId: convId,
            askId,
            choice,
            answer,
          }),
        );
        if (res.applied) {
          // REMEMBER IT LOCALLY TOO — the card must never depend solely on the transcript catching up.
          // String(choice) because choice is the generated PermissionChoice ENUM, not a string: a
          // question carries `answer` and an UNSPECIFIED choice, a permission carries the decision.
          markAskSettled(convId, askId, answer || String(choice));
          setStream(convId, (prev) => ({
            ...prev,
            asks: resolveAsk(prev.asks, askId, outcomeFromChoice(choice)),
          }));
          if (choice === PermissionChoice.ALLOW_SESSION) {
            // A session grant is now live: refresh the grants list (the
            // header's Grants disclosure) so it is visible without a reload.
            qc.invalidateQueries({ queryKey: askKeys.grants(convId) });
          }
          // ATTACH TO THE TURN THIS ANSWER STARTED.
          //
          // An MCP-served ask (claude/opencode/antigravity) is answered by CONTINUING the conversation:
          // the asking turn already ended holding the awaiting marker, so the reply arrives on a turn
          // THIS CLIENT NEVER OPENED. Nothing here attached to it, and the only paths that would were
          // the re-attach effect's rail poll (turn_in_flight, 3s) and the transcript query — which is
          // gated on `turnInFlight`, and with no slot armed the local half was false and the server's
          // flag is only as fresh as the rail poll. So a reply that finished inside that window never
          // appeared until the page was reloaded, which is the TUI's "leave the conversation and come
          // back" reported from the other client.
          //
          // `assistantMessageId` is the new turn's acked id, and a live-ask answer (the orchicon
          // adapter) starts no turn and carries none — that path already streams, so it is left alone.
          //
          // The slot is armed HERE and the WATCH is dialled by the existing restored-slot effect below:
          // that effect exists precisely for a slot this component did not dispatch, and runWatch is
          // declared after this callback (a TDZ error to name it here).
          const turnToAttach = answeredTurnToAttach({
            applied: res.applied,
            expired: res.expired ?? false,
            assistantMessageId: res.assistantMessageId ?? "",
          });
          if (turnToAttach && convId === activeConvId) {
            setStream(convId, (prev) => ({
              ...prev,
              isStreaming: true,
              isThinking: true,
              reconnecting: true,
              pendingReplyId: turnToAttach,
              items: [],
            }));
            restoredWatchRef.current[convId] = true;
          }
        } else {
          setStream(convId, (prev) => ({
            ...prev,
            asks: resolveAsk(prev.asks, askId, {
              kind: "expired",
              detail: res.detail || undefined,
            }),
          }));
          toast.error(res.detail || "This ask is no longer open.", {
            title: "Permission",
          });
        }
      } catch (err: unknown) {
        // Leaves the ask PENDING: a failed reply is not a decision.
        toast.error(String(err instanceof Error ? err.message : err), {
          title: "Permission",
        });
      } finally {
        setAskInFlight((prev) => {
          const next = { ...prev };
          delete next[askId];
          return next;
        });
      }
    },
    [askInFlight, setStream, qc, toast, activeConvId],
  );

  // The effective model answering this conversation: the conversation's own
  // model_ref wins, then the tenant default, then the server's free fallback.
  // Surfacing this directly answers "which model is answering?" — the most
  // common cause of a stuck turn is a silently-fallen-back free model.
  const effectiveModel = useMemo(
    () =>
      activeConv?.modelRef ||
      settings?.defaultAskOrchiconModel ||
      "",
    [activeConv?.modelRef, settings?.defaultAskOrchiconModel],
  );
  // "No model configured" is its own state, and the composer says so rather than naming a model that
  // cannot dispatch. It is fixable in one click (the model chip), so it is a prompt, not an error.
  const isUsingFallbackModel =
    !activeConv?.modelRef && !settings?.defaultAskOrchiconModel;

  // The model the composer's chip reports: the open conversation's effective
  // model, or — on the hero — the pending choice for the conversation about to
  // be created.
  const askModel = activeConvId ? effectiveModel : pendingModel || effectiveModel;

  // Choosing a model in the composer's picker. With a conversation OPEN it
  // retargets THAT conversation (SetConversationModel — applies from the next
  // message). On the hero there is no conversation row yet, so the choice is
  // held for the create.
  const handleAskModelChange = useCallback(
    (ref: string) => {
      if (!ref) return;
      if (!activeConvId) {
        setPendingModel(ref);
        toast.success("Model set for the new conversation", { title: "Ask model" });
        return;
      }
      setConvModel.mutate(
        { id: activeConvId, modelRef: ref },
        {
          onSuccess: () =>
            toast.success("Model set for this conversation", { title: "Ask model" }),
          onError: () => toast.error("Failed to change the model", { title: "Error" }),
        },
      );
    },
    [activeConvId, setConvModel, toast],
  );

  // Sync local mode from active conversation when it loads.
  useEffect(() => {
    if (activeConv?.mode && (activeConv.mode as number) !== ConversationMode.UNSPECIFIED) {
      setLocalMode(activeConv.mode);
    }
  }, [activeConv?.mode]);

  // The reply (or error) is persisted under the acked assistant message id.
  // When it appears via polling AND the turn is no longer in flight, the turn
  // is over — clear the ACTIVE conversation's stream slot (other conversations
  // keep their own state, so a turn running while you browse elsewhere stays
  // intact). When the acked message came back as an ERROR (reply failed after
  // ack), the sent text is copied to the clipboard and the composer is
  // signalled to put it back in the box so the user never loses what they
  // typed.
  //
  // The server mirrors the running reply into the acked row as it is collected
  // (partial content), so a row under pendingReplyId can exist WHILE the turn
  // is still running — a refreshed / second-tab client watches it grow via the
  // 2s ListMessages poll. The turn registry is the terminal authority:
  // finalizing only when serverTurnInFlight is false keeps a partial row from
  // collapsing the re-attached streaming state (Stop button + banner) early.
  //
  // This effect does NOT depend on `streams` (which changes on every streaming
  // chunk): clearing the slot on every chunk while the local stream is still
  // delivering text made the restore effect re-arm it, so the Stop button
  // flickered continuously and could never be clicked. The liveStreamRef guard
  // (a local runStream actively iterating) prevents finalizing a live turn; the
  // effect only finalizes once the local stream has ended, or for a restored
  // server turn with no local stream.
  useEffect(() => {
    if (!activeConvId || !isStreaming || !pendingReplyId || !messages) return;
    if (liveStreamRef.current[activeConvId]) return;
    const acked = messages.find((m) => m.id === pendingReplyId);
    if (!acked) return;
    if (serverTurnInFlight) return;
    if (acked.metadata?.error && !acked.metadata?.stopped) {
      // Reply failed after the message was acked. The composer already cleared
      // on send (the message is persisted in history), but copy the sent text
      // to the clipboard AND signal the composer to put it back in the box so
      // the user never loses what they typed.
      const sent = sentTextRef.current[activeConvId] ?? "";
      if (sent) {
        copyTextToClipboard(sent);
        setRestoreDraft({
          convId: activeConvId,
          text: sent,
          token: Date.now(),
        });
      }
      toast.error("The reply failed. Your message was saved — retry below.", {
        title: "Reply failed",
      });
    }
    setStream(activeConvId, (prev) => ({
      ...prev,
      isStreaming: false,
      isThinking: false,
      reconnecting: false,
      optimisticUserMsg: null,
      pendingReplyId: null,
      sentText: null,
      items: [],
    }));
    delete sentTextRef.current[activeConvId];
    qc.invalidateQueries({ queryKey: askKeys.conversations });
  }, [messages, isStreaming, pendingReplyId, activeConvId, setStream, qc, toast, serverTurnInFlight]);

  // Re-attach a running turn after a refresh / from another tab or device.
  // The in-memory stream slot is gone (or never existed), but the server-side
  // turn registry is authoritative: when it reports a turn in flight for the
  // active conversation and the local slot is idle, restore the slot (Stop
  // button + thinking indicator + completion poll) keyed to the server's
  // pending assistant message id. A live local slot is never overwritten —
  // server state only fills gaps, so a locally-started turn keeps its own
  // stream until it completes.
  //
  // The server's turn flag can LAG the persisted reply by up to a poll cycle
  // (the registry entry is removed before the reply row is written). The acked
  // assistant message row is mirrored as the reply is collected, so a row's
  // presence does NOT mean the turn is done — re-arm whenever the server
  // reports the turn in flight with a pending id, and let the completion
  // effect (which waits for turn_in_flight to clear) resolve the slot once the
  // final reply lands.
  useEffect(() => {
    if (!activeConvId) return;
    const server = conversations?.find((c) => c.id === activeConvId);
    const serverRunning =
      server?.turnInFlight ?? activeConv?.turnInFlight ?? false;
    if (!serverRunning) return;
    if (streams[activeConvId]?.isStreaming) return;
    const pendingId =
      server?.pendingAssistantMessageId ||
      activeConv?.pendingAssistantMessageId ||
      "";
    if (!pendingId) return;
    setStream(activeConvId, (prev) => {
      if (prev.isStreaming) return prev;
      return {
        ...prev,
        isStreaming: true,
        isThinking: true,
        reconnecting: true,
        turnProgressing:
          server?.turnProgressing ?? activeConv?.turnProgressing ?? false,
        pendingReplyId: pendingId || prev.pendingReplyId,
        items: [],
      };
    });
    // Mark the slot as RESTORED (we did not dispatch this turn). The watch
    // re-dial lives in its own effect below, because this one cannot reference
    // runWatch (a later const — naming it here would be a TDZ error). Without
    // the re-dial a PENDING CONSENT ASK never arrives on a restored turn:
    // WatchTurnStream replays open asks to a LATE subscriber, and a re-attached
    // tab is exactly that.
    restoredWatchRef.current[activeConvId] = true;
  }, [activeConvId, activeConv, conversations, streams, setStream]);

  // Keep the slot's turnProgressing fresh while a server turn is re-attached:
  // it is set once at re-arm, but the server recomputes it on every
  // conversations poll (3s) against the tenant's stall window. Syncing it lets
  // the banner flip from "still working" to "turn stalled" without a manual
  // refresh, and keeps the "still working" claim honest.
  useEffect(() => {
    if (!activeConvId) return;
    const server = conversations?.find((c) => c.id === activeConvId);
    const sp = server?.turnProgressing ?? activeConv?.turnProgressing;
    if (sp === undefined) return;
    setStream(activeConvId, (prev) => {
      if (!prev.isStreaming || prev.turnProgressing === sp) return prev;
      return { ...prev, turnProgressing: sp };
    });
  }, [activeConvId, conversations, activeConv, setStream]);

  // ESCAPE MEANS DENY while a consent ask is pending — never a silent dismissal,
  // which would leave the turn waiting with no way back. The card's own handler
  // runs first (the listener is on the card) and calls preventDefault when it
  // consumed the key (collapsing the question card's free-text row), so this
  // document-level listener skips an already-handled Escape and one press never
  // denies twice.
  const oldestPendingAsk = activeConvId
    ? pendingFor(streams[activeConvId]?.asks)[0]
    : undefined;
  useEffect(() => {
    if (!activeConvId || !oldestPendingAsk) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      void handleAskDecision(
        activeConvId,
        oldestPendingAsk.ask.askId,
        PermissionChoice.DENY,
      );
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [activeConvId, oldestPendingAsk, handleAskDecision]);

  const handleNewChat = useCallback(() => {
    setActiveConvId(null);
    // A NEW CONVERSATION STARTS AT THE DEFAULT MODE, the same rule the TUI applies.
    //
    // The operator: "When someone creates a new conversation, it should always default back to brainstorm unless
    // they do /mode again." Without this the mode LEAKED FORWARD: the sync effect only writes localMode when
    // there IS an active conversation, so after New Chat the previous conversation's mode stayed in state and
    // was handed to the next conversation at creation. A mode belongs to the conversation that was set on.
    setLocalMode(ConversationMode.BRAINSTORM);
    // AND THE PROJECT PICK IS CLEARED WITH IT, for the same reason and by the same rule: a workspace
    // belongs to the conversation it was chosen for. Leaving it set would file the NEXT new chat into
    // a workspace the operator picked for the previous one — silent, and the exact class of leak the
    // mode comment above records.
    setComposerProjectId(null);
  }, []);

  const handleDeleteConv = useCallback(
    async (id: string, e: React.MouseEvent) => {
      e.stopPropagation();
      try {
        await deleteConv.mutateAsync(id);
        // Drop the deleted conversation's stream slot (its turn is gone).
        setStreams((prev) => {
          if (!(id in prev)) return prev;
          const next = { ...prev };
          delete next[id];
          return next;
        });
        if (activeConvId === id) {
          setActiveConvId(null);
        }
      } catch {
        toast.error("Failed to delete conversation", { title: "Error" });
      }
    },
    [deleteConv, activeConvId, toast],
  );

  // Start renaming a conversation
  const startRenameConv = useCallback(
    (convId: string, currentTitle: string, e: React.MouseEvent) => {
      e.stopPropagation();
      setRenamingConvId(convId);
      setRenameValue(currentTitle || "");
      requestAnimationFrame(() => renameInputRef.current?.select());
    },
    [],
  );

  // Save conversation rename
  const saveRenameConv = useCallback(
    async (convId: string) => {
      const trimmed = renameValue.trim();
      if (trimmed && trimmed !== conversations?.find((c) => c.id === convId)?.title) {
        try {
          await updateTitle.mutateAsync({ id: convId, title: trimmed });
        } catch {
          toast.error("Failed to rename conversation", { title: "Error" });
        }
      }
      setRenamingConvId(null);
      setRenameValue("");
    },
    [renameValue, conversations, updateTitle, toast],
  );

  // Cancel conversation rename
  const cancelRenameConv = useCallback(() => {
    setRenamingConvId(null);
    setRenameValue("");
  }, []);

  // Start renaming a folder
  const startRenameFolder = useCallback(
    (folderId: string, currentName: string) => {
      setRenamingFolderId(folderId);
      setFolderRenameValue(currentName);
      requestAnimationFrame(() => folderRenameInputRef.current?.select());
    },
    [],
  );

  // Save folder rename
  const saveRenameFolder = useCallback(
    (folderId: string) => {
      const trimmed = folderRenameValue.trim();
      if (trimmed) {
        convPrefs.renameCategory(folderId, trimmed);
      }
      setRenamingFolderId(null);
      setFolderRenameValue("");
    },
    [folderRenameValue, convPrefs],
  );

  // Cancel folder rename
  const cancelRenameFolder = useCallback(() => {
    setRenamingFolderId(null);
    setFolderRenameValue("");
  }, []);

  // Stop a running turn on any conversation — the active conversation's Stop
  // button or a sidebar row's. Aborts the server-side turn (idempotent) and
  // drops the local stream slot so the UI recovers immediately; the
  // conversation-list refetch clears the running indicator once the server
  // finalizes the abort.
  const handleStopConversation = useCallback(
    async (convId: string) => {
      try {
        await abortTurn.mutateAsync(convId);
        streamAbortRef.current[convId]?.abort();
        delete streamAbortRef.current[convId];
        delete streamAckedRef.current[convId];
        liveStreamRef.current[convId] = false;
        delete sentTextRef.current[convId];
        setStream(convId, (prev) => ({
          ...prev,
          isStreaming: false,
          isThinking: false,
          reconnecting: false,
          optimisticUserMsg: null,
          pendingReplyId: null,
          sentText: null,
          items: [],
        }));
        // RE-READ THE TRANSCRIPT, EXACTLY AS A COMPLETED TURN DOES.
        //
        // `items` above is only the LIVE stream buffer; the transcript an operator sees is the
        // durable `messages` query. Dropping the items without invalidating messages left the pane
        // showing an empty conversation plus the stopped-turn error until a manual reload — the
        // client threw away its own copy of text the server had already preserved.
        //
        // The server does keep it: chat.go persists the partial reply with "Turn stopped by the
        // user." under the errUserStop arm, commented "KEEP THE PARTIAL TEXT". The dispatch
        // stream's own finally block invalidates this same key for this same reason (see "ONE FINAL
        // DURABLE FETCH, after the turn ends"); stopping is just the other way a turn ends, and it
        // was the one path that skipped the re-read.
        //
        // The STOPPED TURN'S ROW is written server-side by the abort, so this must land AFTER it —
        // hence invalidate once the mutation has resolved, not before.
        qc.invalidateQueries({ queryKey: askKeys.messages(convId) });
        qc.invalidateQueries({ queryKey: askKeys.conversations });
      } catch {
        toast.error("Failed to stop the reply", { title: "Error" });
      }
    },
    [abortTurn, setStream, toast, qc],
  );

  const handleStopStreaming = useCallback(() => {
    if (!activeConvId) return;
    return handleStopConversation(activeConvId);
  }, [activeConvId, handleStopConversation]);

  // Re-dial a dropped socket on an ACKED turn: opens WatchTurnStream
  // against the in-flight turn's broadcast hub WITHOUT dispatching, so
  // live TextChunk/Reasoning chunks resume appending to the SAME bubbles.
  // Guarded by the dispatch generation: a stale generation (a newer
  // interject owns the slot) never touches the state, and completion
  // still resolves via the ListMessages + turnInFlight poll as today.
  // No duplicate turns (watch dispatches nothing), no dispatchGen race.
  const runWatch = useCallback(
    async (convId: string, replyId: string, gen: number): Promise<void> => {
      streamAbortRef.current[convId]?.abort();
      const ac = new AbortController();
      streamAbortRef.current[convId] = ac;
      let watch;
      try {
        watch = askOrchiconClient.watchTurnStream(
          {
            conversationId: convId,
            assistantMessageId: replyId,
          },
          { signal: ac.signal },
        );
      } catch {
        if (streamAbortRef.current[convId] === ac) delete streamAbortRef.current[convId];
        return; // poll resolves completion; a failed watch is not fatal
      }
      liveStreamRef.current[convId] = true;
      try {
        for await (const chunk of watch) {
          if (dispatchGenRef.current[convId] !== gen) return;
          if (chunk.event.case === "textChunk") {
            const content = chunk.event.value.content;
            if (content) {
              const seq = (chunkSeqRef.current[convId] ?? 0) + 1;
              chunkSeqRef.current[convId] = seq;
              const key = nextChunkKey("st", seq);
              setStream(convId, (prev) => ({
                ...prev,
                reconnecting: false,
                items: appendStreamItem(prev.items, "text", content, key),
              }));
            }
          } else if (chunk.event.case === "reasoning") {
            const content = chunk.event.value.content;
            if (content) {
              const seq = (chunkSeqRef.current[convId] ?? 0) + 1;
              chunkSeqRef.current[convId] = seq;
              const key = nextChunkKey("sr", seq);
              setStream(convId, (prev) => ({
                ...prev,
                reconnecting: false,
                items: appendStreamItem(prev.items, "reasoning", content, key),
              }));
            }
          } else if (chunk.event.case === "heartbeat") {
            // Server keepalive. Beyond clearing the reconnecting banner, this is where the ROTATING
            // ACTIVITY VERB gets its clock: server_time_unix_ms is already on the wire (the proto
            // documents it as the client's means to measure socket age/skew) and this client used to
            // discard it. Number(...) is required — the generated field is a bigint (protoInt64.zero),
            // and `bigint % number` throws.
            const stamp = Number(chunk.event.value.serverTimeUnixMs);
            setStream(convId, (prev) => ({
              ...prev,
              ...(stamp > 0 ? { serverTimeMs: stamp, serverTimeRecvAt: Date.now() } : {}),
              ...(prev.reconnecting ? { reconnecting: false } : {}),
            }));
          } else if (chunk.event.case === "permissionAsk") {
            // The ask arm the GUI never read: a pending consent ask arrives on
            // the SAME turn stream (never a second polling loop).
            applyAsk(convId, chunk.event.value);
          } else if (chunk.event.case === "permissionAskResolved") {
            // SOMEONE ELSE DECIDED — on the WATCH socket too, not just the dispatch
            // socket: a watcher that re-attached mid-turn is exactly the client most
            // likely to be holding a card it did not answer. See the dispatch arm.
            const r = chunk.event.value;
            setStream(convId, (prev) => ({
              ...prev,
              asks: resolveAsk(prev.asks, r.askId, outcomeFromWire(r.outcome)),
            }));
          } else if (chunk.event.case === "error") {
            return; // poll resolves the failure rendering
          }
        }
      } catch {
        // Watch socket dropped again (or aborted on tab hide / unmount / hub close) —
        // the slot stays reconnecting and the poll or visibilitychange re-dial resolves it.
      } finally {
        liveStreamRef.current[convId] = false;
        if (streamAbortRef.current[convId] === ac) {
          delete streamAbortRef.current[convId];
        }
      }
    },
    [setStream, applyAsk],
  );

  // Re-dial the watch for a slot we RESTORED rather than dispatched (see the
  // re-attach effect above). It lives here, after runWatch, because the
  // re-attach effect cannot reference runWatch at all. The generation is pinned
  // BEFORE dialling: on a fresh page load the map is empty, and the watch's own
  // `dispatchGenRef !== gen` guard would otherwise reject every chunk it
  // delivered — including a replayed consent ask.
  useEffect(() => {
    if (!activeConvId) return;
    if (!restoredWatchRef.current[activeConvId]) return;
    const slot = streams[activeConvId];
    if (!slot?.reconnecting || !slot.pendingReplyId) return;
    restoredWatchRef.current[activeConvId] = false;
    const gen = dispatchGenRef.current[activeConvId] ?? 0;
    dispatchGenRef.current[activeConvId] = gen;
    void runWatch(activeConvId, slot.pendingReplyId, gen);
  }, [activeConvId, streams, runWatch]);

  // Streaming helper — takes convId as a parameter so it is never stale.
  // Mutates the given conversation's OWN stream slot via functional
  // updaters, so a turn keeps running (and the UI keeps updating) even
  // while the user is browsing a different conversation. Returns `true`
  // when the stream observed TurnStarted (server acked/persisted the
  // user message); `false` on any pre-ack failure.
  const activeDesignerPathRef = useRef("");
  const runStream = useCallback(
    async (
      convId: string,
      text: string,
      attachments: AttachmentInput[] | undefined,
      mode: "send" | "interject",
    ): Promise<boolean> => {
      const gen = (dispatchGenRef.current[convId] ?? 0) + 1;
      dispatchGenRef.current[convId] = gen;

      streamAbortRef.current[convId]?.abort();
      const ac = new AbortController();
      streamAbortRef.current[convId] = ac;
      streamAckedRef.current[convId] = false;

      const activeDesignerPath = activeDesignerPathRef.current;
      const stream =
        mode === "interject"
          ? askOrchiconClient.interjectConversationTurn(
              {
                conversationId: convId,
                message: text,
                attachments: attachments ?? [],
                activeDesignerPath,
              },
              { signal: ac.signal },
            )
          : askOrchiconClient.chatStream(
              {
                conversationId: convId,
                message: text,
                attachments: attachments ?? [],
                activeDesignerPath,
              },
              { signal: ac.signal },
            );

      // fail tears down the stream slot ONLY when the turn was never acked
      // (no pendingReplyId) AND this stream is still the current dispatch.
      // Once acked, the server-side collector runs on a request-independent
      // context — a dropped socket (network blip, server restart,
      // backgrounded tab) must NOT orphan the turn from the UI: the slot
      // stays streaming so the Stop button and the interject input remain,
      // and the existing ListMessages poll resolves completion when the
      // persisted reply/error appears. A stale generation (a newer interject
      // owns the slot) never touches the state. On an ACKED turn the live
      // stream is re-dialled via WatchTurnStream (same gen guard) so chunks
      // resume appending instead of freezing until the poll resolves.
      const fail = (err?: unknown) => {
        let watchReplyId: string | null = null;
        setStream(convId, (prev) => {
          if (dispatchGenRef.current[convId] !== gen) {
            return prev;
          }
          if (prev.pendingReplyId) {
            watchReplyId = prev.pendingReplyId;
            return { ...prev, isThinking: false, reconnecting: true };
          }
          return {
            ...prev,
            isStreaming: false,
            isThinking: false,
            reconnecting: false,
            optimisticUserMsg: null,
            items: [],
          };
        });
        if (watchReplyId) {
          void runWatch(convId, watchReplyId, gen);
        }
        if (err) {
          toast.error(String(err instanceof Error ? err.message : err), { title: "Chat error" });
        }
      };

      let acked: boolean = false;
      liveStreamRef.current[convId] = true;
      try {
        for await (const chunk of stream) {
          if (chunk.event.case === "turnStarted") {
            const assistantMessageId = chunk.event.value.assistantMessageId;
            // KEEP the transcript when the ack carries the reply the slot was
            // already showing (the normal interject case): clearing it here would
            // blank the in-flight reply mid-turn.
            setStream(convId, (prev) => ({
              ...prev,
              ...(turnStartedStreamState(prev, assistantMessageId).keepItems ? {} : { items: [] }),
              pendingReplyId: assistantMessageId,
              reconnecting: false,
            }));
            acked = true;
            streamAckedRef.current[convId] = true;
            // THE RAIL IS REFRESHED AT ONCE, so the row marks the conversation it just started. The ack is
            // the FIRST moment the turn provably exists server-side, and the running set already includes
            // this conversation from the LOCAL half (streams[convId].isStreaming, set by sendStreaming before
            // the call) — so this invalidate makes the sidebar row catch up without waiting for the 3s/5s list
            // poll. That is the "a send is reflected promptly" half of "the rail's running marker misses
            // active turns": before it, a just-sent turn's row could lag by seconds.
            qc.invalidateQueries({ queryKey: askKeys.conversations });
          } else if (chunk.event.case === "textChunk") {
            const content = chunk.event.value.content;
            if (content) {
              const seq = (chunkSeqRef.current[convId] ?? 0) + 1;
              chunkSeqRef.current[convId] = seq;
              const key = nextChunkKey("st", seq);
              setStream(convId, (prev) => ({
                ...prev,
                items: appendStreamItem(prev.items, "text", content, key),
              }));
            }
          } else if (chunk.event.case === "reasoning") {
            const content = chunk.event.value.content;
            if (content) {
              const seq = (chunkSeqRef.current[convId] ?? 0) + 1;
              chunkSeqRef.current[convId] = seq;
              const key = nextChunkKey("sr", seq);
              setStream(convId, (prev) => ({
                ...prev,
                items: appendStreamItem(prev.items, "reasoning", content, key),
              }));
            }
          } else if (chunk.event.case === "heartbeat") {
            // Server keepalive. This is the WATCH (re-dial) arm, and it must feed the verb rotation's
            // clock too — a watcher that re-attached mid-turn is the client least likely to hold a
            // stamp. Same Number(...) coercion as the dispatch arm: the field is a bigint on the wire.
            const stamp = Number(chunk.event.value.serverTimeUnixMs);
            setStream(convId, (prev) => ({
              ...prev,
              ...(stamp > 0 ? { serverTimeMs: stamp, serverTimeRecvAt: Date.now() } : {}),
              ...(prev.reconnecting ? { reconnecting: false } : {}),
            }));
          } else if (chunk.event.case === "permissionAsk") {
            applyAsk(convId, chunk.event.value);
          } else if (chunk.event.case === "permissionAskResolved") {
            // SOMEONE ELSE DECIDED. The ask reaches every watcher of the turn, but only
            // the answering client cleared its own copy — so a decision made in the TUI
            // left this client showing a live-looking, inert card, and it cannot be
            // inferred: a permission ask has no durable per-ask row to reconcile
            // against. The collector publishes the outcome precisely so this can settle.
            const r = chunk.event.value;
            setStream(convId, (prev) => ({
              ...prev,
              asks: resolveAsk(prev.asks, r.askId, outcomeFromWire(r.outcome)),
            }));
          } else if (chunk.event.case === "error") {
            toast.error(chunk.event.value.message);
            fail();
            return false;
          }
        }
        if (!acked) {
          fail();
        }
        // ONE FINAL DURABLE FETCH, after the turn ends.
        //
        // The turn's tool calls land on the message row at FINALIZE — after the
        // last chunk — and this stream's poll stops the moment streaming ends
        // (`transcriptPollMs(turnInFlight)`). So without this the newest durable
        // content can go unfetched, and a recorded ask_user call
        // does not appear in the GUI at all. The operator: "it never popped up in
        // the GUI but was in the TUI" — the TUI happened to re-read, the GUI had
        // no reason to. The same race hid the tool calls of a just-finished reply
        // until the page was reloaded.
        qc.invalidateQueries({ queryKey: askKeys.messages(convId) });
      } catch (err: unknown) {
        if (ac.signal.aborted) {
          // Intentional abort (tab hidden, unmount, or superseded dispatch).
          // On tab-hide after ack, keep the slot attached so visibilitychange
          // re-dials WatchTurnStream when the tab becomes visible again.
          if (acked && hiddenPauseRef.current && dispatchGenRef.current[convId] === gen) {
            setStream(convId, (prev) => ({ ...prev, isThinking: false, reconnecting: true }));
          }
          return acked;
        }
        fail(err);
      } finally {
        liveStreamRef.current[convId] = false;
        if (streamAbortRef.current[convId] === ac) {
          delete streamAbortRef.current[convId];
          delete streamAckedRef.current[convId];
        }
      }
      return acked;
    },
    [toast, setStream, runWatch, applyAsk, qc],
  );

  // Release open Ask stream sockets when the tab is hidden or the route unmounts
  // so background tabs do not hold HTTP/1.1 connection slots (6 per origin).
  // Acked turns keep running server-side; on return to visible we re-dial
  // WatchTurnStream seamlessly.
  useEffect(() => {
    const onVisibilityChange = () => {
      if (document.visibilityState === "hidden") {
        hiddenPauseRef.current = true;
        for (const [cid, ac] of Object.entries(streamAbortRef.current)) {
          if (streamAckedRef.current[cid] !== false) {
            ac.abort();
          }
        }
      } else {
        hiddenPauseRef.current = false;
        for (const [cid, slot] of Object.entries(streamsRef.current)) {
          if (slot.isStreaming && slot.pendingReplyId && !liveStreamRef.current[cid]) {
            const gen = dispatchGenRef.current[cid] ?? 0;
            dispatchGenRef.current[cid] = gen;
            void runWatch(cid, slot.pendingReplyId, gen);
          }
        }
      }
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      document.removeEventListener("visibilitychange", onVisibilityChange);
      for (const ac of Object.values(streamAbortRef.current)) {
        ac.abort();
      }
      streamAbortRef.current = {};
      streamAckedRef.current = {};
    };
  }, [runWatch]);

  // A normal send: starts a fresh turn on the conversation.
  const sendStreaming = useCallback(
    async (convId: string, text: string, attachments?: AttachmentInput[]): Promise<boolean> => {
      setStream(convId, (prev) => ({
        ...prev,
        optimisticUserMsg: text,
        isStreaming: true,
        isThinking: true,
        reconnecting: false,
        pendingReplyId: null,
        sentText: text,
        items: [],
      }));
      sentTextRef.current[convId] = text;
      return runStream(convId, text, attachments, "send");
    },
    [runStream, setStream],
  );

  // An interjection: sent while a turn is already streaming. The server ADDS the
  // message to that turn — it persists it (so it shows up in the transcript like
  // any other user message) and injects it into the live session, so the model
  // treats it as more context for the work in hand. Nothing is aborted.
  //
  // The ack still carries an assistant message id: the RUNNING turn's, because the
  // reply this message just joined is the one that continues. The stream slot
  // therefore keeps pointing at the message the operator was already watching.
  const interjectStreaming = useCallback(
    async (convId: string, text: string, attachments?: AttachmentInput[]): Promise<boolean> => {
      // PRESERVE the running reply's identity and transcript until the ack
      // arrives: clearing pendingReplyId/items here made a pre-ack failure drop
      // isStreaming with the interjection lost (see lib/ask-composer-send).
      setStream(convId, (prev) => ({
        ...prev,
        ...interjectStreamState(prev),
        optimisticUserMsg: text,
        isStreaming: true,
        isThinking: true,
        reconnecting: false,
        sentText: text,
      }));
      sentTextRef.current[convId] = text;
      return runStream(convId, text, attachments, "interject");
    },
    [runStream, setStream],
  );

  // handleCompactConversation runs the /compact composer command. The server owns
  // the policy (it may decline with a reason), so the outcome is passed back
  // STRUCTURED rather than flattened to a string: `compacted` lets the caller
  // render a decline as information instead of a success.
  const handleCompactConversation = useCallback(
    async (conversationId: string): Promise<{ detail: string; compacted: boolean }> => {
      const res = await compactConv.mutateAsync(conversationId);
      // The server never estimates: a non-zero size is a real measurement, so a
      // zero is omitted rather than shown as "0 tokens".
      const before = Number(res.contextTokensBefore ?? 0);
      const after = Number(res.contextTokensAfter ?? 0);
      const size = before > 0 ? ` (${before} → ${after} tokens)` : "";
      const verdict = res.detail || (res.compacted ? "conversation compacted" : "nothing to compact");
      return { detail: `${verdict}${size}`, compacted: res.compacted };
    },
    [compactConv],
  );

  const handleSendMessage = useCallback(
    async (text: string, attachments?: AttachmentInput[]): Promise<boolean> => {
      if (!text.trim() || !activeConvId) return false;
      if (isStreaming || serverTurnInFlight) {
        // Send while streaming = interject: the server ADDS this message to the
        // reply in flight (it persists it and injects it into the live session,
        // so the model picks it up as more context) without aborting anything.
        // Never the "another reply already processing" dead-end.
        // serverTurnInFlight covers the case where THIS browser's slot is
        // idle but the turn is running server-side (started here before a
        // refresh, or in another tab/device): the poll may not have re-armed
        // the slot yet, but a send must still interject, not double-start.
        const ok = await interjectStreaming(activeConvId, text, attachments);
        if (!ok) {
          copyTextToClipboard(text);
        }
        return ok;
      }
      const ok = await sendStreaming(activeConvId, text, attachments);
      if (!ok) {
        copyTextToClipboard(text);
      }
      return ok;
    },
    [activeConvId, isStreaming, serverTurnInFlight, sendStreaming, interjectStreaming],
  );

  // handleMessageAction performs the operator's two edit verbs on a user message.
  //
  // Both go through ONE mutation because both are the same server operation with a different mode, and both
  // need the same two effects: the transcript shrinks AND the conversation's model session is recycled, which
  // is what takes the text out of the model's context as well as off the screen. The response says whether a
  // session was actually reset, so the operator is told what happened rather than left to assume.
  const handleMessageAction = useCallback(
    async (message: ChatMessage, action: MessageActionValue): Promise<void> => {
      if (!activeConvId) return;
      const res = await deleteMessage.mutateAsync({ messageId: message.id, mode: modeForAction(action) });
      const removed = action === MessageAction.Undo ? "Message removed" : "Conversation reverted";
      // A REVERT HANDS THE MESSAGE BACK TO THE COMPOSER.
      //
      // The operator: "a revert should also put the message you selected back into the composer". Revert
      // removes the message, so without this its text is gone from the interface entirely — the operator would
      // have to retype a question they had already written, which is the one thing removing it should not cost.
      // The composer is the natural home for it: the text comes back as a DRAFT, editable, and sending it starts
      // the conversation again from exactly where it was cut.
      //
      // UNDO DOES NOT DO THIS, deliberately. Undo leaves the message's reply in place, so putting the question
      // back in the composer would set up a duplicate — the transcript would already read as though it had been
      // asked and answered.
      //
      // It reuses setRestoreDraft, the SAME path a failed send uses, so there is one "put this text back in the
      // box" mechanism rather than a second one that could drift. token makes a repeated revert re-trigger.
      if (restoresComposer(action)) {
        setRestoreDraft({ convId: activeConvId, text: message.content, token: Date.now() });
      }
      toast.success(
        res.sessionReset
          ? `${removed} and the model's context was reset for the next turn.`
          : `${removed}.`,
        { title: "Ask Orchicon" },
      );
    },
    // setRestoreDraft is a useState setter (stable), so it is not listed; the rest are read inside.
    [activeConvId, deleteMessage, toast],
  );

  const handleRetry = useCallback((): Promise<boolean> => {
    const lastUser = messages
      ?.slice()
      .reverse()
      .find((m) => m.role === "user");
    if (lastUser?.content) {
      return handleSendMessage(lastUser.content);
    }
    return Promise.resolve(false);
  }, [messages, handleSendMessage]);

  // Optimistic mode toggle — flips local state immediately, API in background.
  const handleModeChange = useCallback(
    (next: ConversationMode) => {
      const prev = localMode;
      setLocalMode(next);
      if (activeConvId) {
        setMode.mutate(
          { id: activeConvId, mode: next },
          {
            onError: () => {
              setLocalMode(prev);
              toast.error("Failed to change mode", { title: "Error" });
            },
          },
        );
      }
    },
    [localMode, activeConvId, setMode, toast],
  );

  // The FULLSEND toggle. NO OPTIMISTIC FLIP HERE, unlike the mode above.
  //
  // The mode can flip locally and roll back because a wrong mode is merely a wrong persona for
  // one turn. This is the permission gate: rendering it "on" before the server has confirmed
  // would tell the operator the gate is down while it is still up, and they would proceed on
  // that. So the control re-renders from Conversation.fullsend (which the mutation's
  // invalidation refreshes) and this handler only reports failure.
  const handleFullsendChange = useCallback(
    (next: boolean) => {
      if (!activeConvId) {
        // There is deliberately no pending form: a bypass armed for a conversation the operator
        // has not opened is one they did not knowingly turn on (the leak the conversation mode
        // had, and had fixed the same way). The control is not rendered without a conversation,
        // so this is a guard against a future caller rather than a reachable path.
        toast.error("Open a conversation first — fullsend applies to one conversation", {
          title: "Fullsend",
        });
        return;
      }
      setFullsend.mutate(
        { id: activeConvId, enabled: next },
        {
          onError: () =>
            toast.error("Failed to change fullsend — permissions are unchanged", {
              title: "Error",
            }),
        },
      );
    },
    [activeConvId, setFullsend, toast],
  );

  // DnD sensors
  const dndSensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
  );

  // Click-suppression standard (mirrors CategoryDndContext): after a dnd-kit
  // drag the browser dispatches a synthetic click whose propagation path is
  // only [target -> document], so a document capture-phase listener is the
  // only reliable place to consume it — otherwise the release click lands on
  // the row/folder under the pointer and selects/toggles it mid-drop.
  const suppressClickRef = useRef(false);
  useEffect(() => {
    const onCaptureClick = (e: MouseEvent) => {
      if (suppressClickRef.current) {
        e.preventDefault();
        e.stopPropagation();
        suppressClickRef.current = false;
      }
    };
    document.addEventListener("click", onCaptureClick, true);
    return () => document.removeEventListener("click", onCaptureClick, true);
  }, []);
  const armClickSuppressionBackstop = useCallback(() => {
    window.setTimeout(() => {
      suppressClickRef.current = false;
    }, 300);
  }, []);

  // Handle drag start
  const handleDragStart = useCallback(
    (event: { active: { id: string | number } }) => {
      suppressClickRef.current = true;
      setActiveDragId(String(event.active.id));
      setOverFolderId(null);
    },
    [],
  );

  // Handle drag over (for visual feedback on folder drop targets)
  const handleDragOver = useCallback(
    (event: DragOverEvent) => {
      const { over } = event;
      if (over?.id) {
        setOverFolderId(String(over.id));
      } else {
        setOverFolderId(null);
      }
    },
    [],
  );

  // Handle drag end (assign conversation to folder)
  const handleDragEnd = useCallback(
    (event: DragEndEvent) => {
      // Backstop: keep the flag set long enough that the drag's post-mouseup
      // click lands inside it, then clear (mirrors CategoryDndContext).
      armClickSuppressionBackstop();
      const { active, over } = event;
      setActiveDragId(null);
      setOverFolderId(null);
      if (!over) return;
      const convId = String(active.id);
      const targetId = String(over.id);
      // Drop on "uncategorized" = remove the category assignment (the project is untouched: a project is the
      // WORKSPACE and a category is a label, so this drag changes one and not the other).
      if (targetId === "__uncategorized__") {
        convPrefs.assignItem(convId, "");
      } else {
        // Drop on a folder
        const targetFolder = convPrefs.state.categories.find((c) => c.id === targetId);
        if (targetFolder) {
          convPrefs.assignItem(convId, targetId);
        }
      }
    },
    [convPrefs, armClickSuppressionBackstop],
  );

  // A cancelled drag (e.g. Escape) still ends with a possible click under the
  // pointer — arm the same backstop so a stray click is suppressed and the
  // flag clears shortly after (mirrors CategoryDndContext).
  const handleDragCancel = useCallback(() => {
    armClickSuppressionBackstop();
    setActiveDragId(null);
    setOverFolderId(null);
  }, [armClickSuppressionBackstop]);

  // THE PROJECT SCOPE. A project is a WORKSPACE: the sidebar shows one at a time, and the categories reappear
  // inside it holding only that scope's conversations. Remembered in browser localStorage only (persists
  // across Web reloads and within a Desktop session; TUI intentionally keeps its launch-directory default in
  // internal/tui/railprojects.go). Defaults to All projects so nothing is hidden on first load.
  const [projectScope, setProjectScope] = usePersistentState<string>(
    "ask-orchicon:projectScope",
    ALL_PROJECTS,
  );
  const projectScopeOptions = useMemo(() => scopeOptions(projects, conversations), [projects, conversations]);
  useEffect(() => {
    if (convsLoading || projects === undefined) return;
    const resolved = resolveRememberedScope(projectScope, projectScopeOptions);
    if (resolved !== projectScope) {
      setProjectScope(resolved);
    }
  }, [convsLoading, projects, projectScope, projectScopeOptions, setProjectScope]);
  // SCOPE, THEN SEARCH — and at this ONE point, so every consumer (the folders, the row list, and
  // "select all of what is shown") agrees about what is visible. Search narrows what you are already
  // looking at, so it can never surface a conversation from a project you have scoped away.
  const scopedConversations = useMemo(
    () =>
      filterConversationsBySearch(
        filterConversationsByScope(conversations, projectScope),
        convSearch,
      ),
    [conversations, projectScope, convSearch],
  );
  // The selected project when the scope names a REAL project, so a new conversation can be created in it. An
  // unscoped view (All projects) or the No-project scope creates unassigned, which is what it always did.
  const scopeProjectId = useMemo(() => {
    if (projectScope === ALL_PROJECTS || projectScope === "") return "";
    return projects?.some((p) => p.id === projectScope) ? projectScope : "";
  }, [projectScope, projects]);

  // setConvProject moves a conversation into a project — the row's "move to project" action. The sidebar is
  // SCOPED by project rather than showing one folder per project, so this is an explicit per-conversation
  // action rather than a drop target.
  const setConvProject = useSetConversationProject();

  // renderMoveControl builds a conversation row's "move to project" control. A render prop rather than a plain
  // callback, because the control is a popover with its own open state — and constructing it here is what lets
  // the row reuse the SAME control as the sidebar header, so one place decides the option list, the archived
  // marker and the unknown-project fallback. "All projects" is filtered out: it is a way to LOOK at the list,
  // not a place to put a conversation.
  //
  // This is the sidebar's answer to the drag-to-project gesture the first attempt had. With projects as a
  // SCOPE there is no project folder to drop onto, and moving a chat between workspaces still has to be
  // possible from the row itself.
  const renderMoveControl = useCallback(
    (convId: string, currentProjectId: string) => (
      <ProjectScopeSelect
        compact
        label="Move to project"
        options={projectScopeOptions.filter((o) => o.value !== ALL_PROJECTS)}
        value={currentProjectId}
        onChange={(next) => {
          setConvProject.mutate(
            { id: convId, projectId: next },
            { onError: () => toast.error("Failed to move conversation", { title: "Error" }) },
          );
        }}
      />
    ),
    [projectScopeOptions, setConvProject, toast],
  );

  // Sync the composer's project from the open conversation, exactly as the mode above is synced: an
  // explicit choice is cleared when the open conversation changes, so the pill always shows the row it
  // would actually write to rather than a stale pick from a previous chat.
  useEffect(() => {
    setComposerProjectId(null);
  }, [activeConvId]);

  // THE PROJECT THE COMPOSER SHOWS AND USES. When a conversation is open, the pill reflects THAT
  // conversation's bound project (never falling back to the sidebar's scopeProjectId); on the hero screen,
  // an explicit pick wins or falls back to the sidebar's scope. The DECISION lives in
  // lib/conversationProjects as a pure function because this route cannot be rendered by the test setup.
  const activeConvProjectId =
    conversations?.find((c) => c.id === activeConvId)?.projectId ??
    activeConv?.projectId ??
    "";
  const effectiveProjectId = composerProjectForView({
    activeConvId,
    activeConvProjectId,
    pickedProjectId: composerProjectId,
    scopeProjectId,
    projects,
  });

  // THE FILE RAIL MOUNTS ONLY WHILE IT IS ACTUALLY SHOWABLE. FileRail's root
  // listing polls every 5 s and has no enabled flag, so mounting it while closed
  // would poll a closed rail forever; and without a project there is nothing to
  // browse. `fileOpen` itself is deliberately NOT cleared when the project goes
  // away, so the rail reappears once the conversation is bound again.
  // ---- THE MULTI-PANE WORKSPACE ---------------------------------------------
  //
  // Five panes (File View, Chat, Diff View, Designer, Conversations), each opened and
  // closed by its own ActivityBar button, side by side, resizable and reorderable. `order`,
  // `open`, `widths` and `active` all live in ONE persisted object (see workspaceLayout.ts),
  // which replaces the old rail's four keys — open flag, active tab, side and width.
  const { layout: workspace, dispatch: workspaceDispatch } = useWorkspaceLayout();
  const narrow = useIsNarrow();

  // The Designer's active asset: an auto-open from a finished turn, or a manual
  // "Open in Designer". The manual one wins, because the operator asked for it.
  const [manualAsset, setManualAsset] = useState<DesignerAsset | null>(null);
  // The asset the auto-open rule has already been applied for (see the effect below).
  const [autoOpenClaim, setAutoOpenClaim] = useState<string | null>(null);
  const effectiveProjectDir =
    projects?.find((p) => p.id === effectiveProjectId)?.projectDir ?? "";
  const autoOpen = useDesignerAutoOpen(
    messages,
    turnInFlight,
    effectiveProjectId,
    effectiveProjectDir,
    // The conversation whose artifact .md files a written-outside-the-project markdown path
    // is served through (GET /api/v1/ask/conversations/{id}/artifact). Without it an artifact
    // asset cannot be built and the Designer stays closed for that turn.
    activeConvId ?? undefined,
  );
  const designerAsset = manualAsset ?? autoOpen.asset;
  activeDesignerPathRef.current =
    workspace.open.designer && designerAsset
      ? designerAsset.source === "url"
        ? designerAsset.name
        : designerAsset.path
      : "";

  // AC4: a turn that produced a Designer asset opens the rail ON THE DESIGNER TAB.
  //
  // CLAIMED PER ASSET, WHICH IS THE WHOLE POINT. The obvious version of this effect
  // re-applies whenever ANY dependency changes — and `safeWorkbenchTab` is one of
  // them — so it fought the operator: click "Files" after a turn opened the
  // Designer and the effect put them straight back on Designer, forever, as long as
  // the auto-opened asset was still held. A tab the operator chose is never overruled
  // by an asset they were shown once.
  //
  // The claim also covers the second asset of the same turn (`applyAutoOpen`, which
  // `claimAutoOpen` delegates to, short-circuits when already open on Designer, so
  // nothing remounts and no unsaved edit is dropped), and a MANUAL close is not
  // undone: reopening the rail lands wherever the operator left it.
  //
  // The rule itself lives in `claimDesignerAutoOpen` (workspaceLayout) so it is unit-tested
  // rather than inferred from a click — see workspaceLayout.test.ts.
  useEffect(() => {
    if (!autoOpen.open || !autoOpen.asset) return;
    const a = autoOpen.asset;
    // The rule decides on the KIND, which the asset does not carry: it is derived
    // from the asset's own path (or, for a URL asset, its mime type).
    const kind = designerKindFor(
      a.source === "url" ? a.name : a.path,
      a.source === "url" ? a.mimeType : undefined,
    );
    if (!kind) return; // not a Designer asset (shouldn't happen) — leave the workspace alone
    const claim = claimDesignerAutoOpen(
      workspace,
      { key: assetKey(a) },
      autoOpenClaim,
      narrow,
    );
    if (claim.claimed !== autoOpenClaim) setAutoOpenClaim(claim.claimed);
    // THE NARROW RULE GOES WITH THE CLAIM: the reducer's `autoOpenDesigner` opens the Designer AND,
    // below 768px, makes it the active pane — where a bare `open` would open a pane the row is not
    // drawing, and the operator would see nothing happen after a finished turn.
    if (claim.layout !== workspace) workspaceDispatch({ type: "autoOpenDesigner", narrow });
  }, [autoOpen.open, autoOpen.asset, workspace, autoOpenClaim, narrow, workspaceDispatch]);

  /**
   * "Open in Designer" from the Files pane, a chat bubble, or a markdown link.
   *
   * IT DOES NOT CLOSE ANYTHING ELSE. That is the AC1 rule, and it lives in the reducer
   * (`autoOpenDesigner`) rather than here, so it is unit-tested rather than inferred.
   */
  const openInDesignerAt = useCallback(
    (path: string, projectOverride?: string) => {
      const pid = projectOverride || effectiveProjectId;
      if (!pid) return;
      setManualAsset({ source: "project", projectId: pid, path });
      // showPaneAction, not a bare `open`: below 768px the row draws one pane, so the Designer has
      // to become the ACTIVE pane for this click to be visible at all.
      workspaceDispatch(showPaneAction("designer", narrow));
    },
    [effectiveProjectId, narrow, workspaceDispatch],
  );

  /**
   * "Open in Designer" for a CONVERSATION ARTIFACT markdown link in the transcript: the asset is
   * a URL asset whose src is the conversation artifact endpoint (the file lives OUTSIDE projectDir,
   * so the project media route cannot serve it). Same AC1 rule as openInDesignerAt — nothing else
   * closes — and the same showPaneAction for the narrow layout.
   */
  /**
   * ownerProjectOfAbsolutePath — the registered project containing this absolute path.
   *
   * Longest-prefix wins, and the comparison is on SEGMENT boundaries so
   * `/gamehouse/x.png` is not treated as inside `/game`. Returns the project-relative path
   * the project routes need, because they never take an absolute one.
   */
  const ownerProjectOfAbsolutePath = useCallback(
    (path: string, list: readonly { id: string; projectDir?: string }[] | undefined) => {
      let best: { id: string; rel: string } | null = null;
      let bestLen = -1;
      for (const p of list ?? []) {
        const dir = (p.projectDir ?? "").trim().replace(/\/+$/, "");
        if (dir === "") continue;
        if (path === dir || path.startsWith(`${dir}/`)) {
          if (dir.length > bestLen) {
            bestLen = dir.length;
            best = { id: p.id, rel: path.slice(dir.length).replace(/^\/+/, "") };
          }
        }
      }
      return best;
    },
    [],
  );

  /**
   * openAbsoluteInDesigner — a link to an absolute path the artifact route cannot serve.
   *
   * Agent output lands where the agent writes it (antigravity: ~/.gemini/.../brain). If that
   * path happens to be inside a REGISTERED project it becomes a project asset, because the
   * project routes resolve a real text reader; otherwise it takes the absolute door.
   */
  const openAbsoluteInDesigner = useCallback(
    (path: string) => {
      const owner = ownerProjectOfAbsolutePath(path, projects);
      if (owner) {
        setManualAsset({ source: "project", projectId: owner.id, path: owner.rel });
      } else {
        setManualAsset({ source: "absolute", path });
      }
      workspaceDispatch(showPaneAction("designer", narrow));
    },
    [projects, ownerProjectOfAbsolutePath, narrow, workspaceDispatch],
  );

  const openArtifactInDesigner = useCallback(
    (path: string) => {
      if (!activeConvId) return;
      setManualAsset({
        source: "url",
        src: conversationArtifactUrl(activeConvId, path),
        name: baseName(path),
        mimeType: "text/markdown",
      });
      workspaceDispatch(showPaneAction("designer", narrow));
    },
    [activeConvId, narrow, workspaceDispatch],
  );

  /**
   * "Open in File View" from a markdown link or a chat bubble.
   *
   * A line range is carried alongside the path because the link had one: `[entry](src/a.ts#L10-L20)`
   * that opens at line 1 has thrown away the half of the sentence that named the range.
   */
  const openInFileView = useCallback(
    (path: string, range: LineRange | null) => {
      if (!effectiveProjectId) return;
      setFilePath(path);
      // THE FILE TAB, EXPLICITLY. Selecting a path and opening the pane are not enough:
      // FileRail's `activePane` is chosen by its own `tab` state, and that state is PERSISTED
      // ("ask-orchicon:fileTab"). An operator who last used the tree sits on `tab === "tree"`,
      // so a link click opened the rail ON THE TREE — showing the tree beside the file, not the
      // file. From the transcript that reads as "the link opened the file manager and nothing
      // else", which is exactly the bug. The tree click does not need this because selectFile
      // calls onTabChange("file") itself (FileRail.tsx); the LINK path never went through it.
      setFileTab("file");
      // And the same narrow rule for File View — see showPaneAction.
      workspaceDispatch(showPaneAction("files", narrow));
      // The range is carried by the LINK but FileRail's preview has no per-line elements to scroll
      // to yet, so it is reported rather than dropped: the operator at least sees WHICH lines the
      // link named. DECISION (revisitable): scroll once FileContent draws line elements.
      if (range) {
        useToastStore.getState().push({
          kind: "info",
          message: `Opened ${path} — the link also pointed at lines ${range.start}-${range.end}.`,
        });
      }
    },
    [effectiveProjectId, narrow, setFilePath, setFileTab, workspaceDispatch],
  );

  /** A note about the active Designer file goes to the conversation as a message. */
  const sendDesignerNote = useCallback(
    async (text: string): Promise<boolean> => handleSendMessage(text),
    [handleSendMessage],
  );

  /**
   * MOD+SHIFT+E's action: open File View and Chat if BOTH are closed, otherwise close both.
   *
   * The chord used to toggle ONE rail. With five panes there is no single thing to toggle, so it
   * toggles the pair an operator wants together — the file tree beside the transcript.
   */
  const toggleWorkbench = useCallback(() => {
    const bothOpen = workspace.open.files && workspace.open.chat;
    for (const id of ["files", "chat"] as const) {
      // Opening goes through showPaneAction so the chord works on a narrow screen too, where an
      // `open` alone would open panes the row is not drawing.
      workspaceDispatch(bothOpen ? { type: "close", id } : showPaneAction(id, narrow));
    }
  }, [workspace.open.files, workspace.open.chat, narrow, workspaceDispatch]);

  // MOD+SHIFT+E TOGGLES THE WORKBENCH RAIL. NOT Mod+F (that is transcript search,
  // the effect above), NOT Escape (that denies a pending ask below), and never a
  // bare printable key — `isFileRailChord` owns those rules and their collision
  // audit (`components/files/fileRailChord.ts`). `preventDefault` runs only on a
  // match so the chord cannot eat a keystroke another handler needed.
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.defaultPrevented || !isFileRailChord(e)) return;
      e.preventDefault();
      toggleWorkbench();
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [toggleWorkbench]);

  // The option list for the composer pill: the same choices the rail's move control offers, minus
  // "All projects" (a way to LOOK at the list, not a place to put a conversation).
  const composerProjectOptions = useMemo(
    () => composerProjectChoices(projectScopeOptions),
    [projectScopeOptions],
  );

  // handleComposerProjectChange writes the project the way the OTHER project control on this page
  // does. See its sibling above (setConvProject): the SAME rpc, so the two clients — and the two
  // controls in this one — cannot disagree about what "belongs to a project" means.
  //
  // WITH NO OPEN CONVERSATION THERE IS NOTHING TO WRITE, so the choice is simply held for the create
  // that follows (keeping "" intact for "No project" rather than coercing to null); with one open, the
  // choice is applied immediately and the optimistic pick clears on settle so server state drives the pill.
  const handleComposerProjectChange = useCallback(
    (next: string) => {
      setComposerProjectId(next);
      if (activeConvId) {
        setConvProject.mutate(
          { id: activeConvId, projectId: next },
          {
            onError: () => toast.error("Failed to move conversation", { title: "Error" }),
            onSettled: () => setComposerProjectId(null),
          },
        );
      }
    },
    [activeConvId, setConvProject, toast],
  );

  // --- CONVERSATION RAIL: BULK OPERATIONS --------------------------------------------------
  //
  // The rail could always be scoped by project and its rows could be deleted ONE AT A TIME. What it
  // could not do was act on a SET — so "delete every conversation matching this name" meant clicking
  // delete once per row. These handlers are that missing half, and they always act on
  // `convSelected` intersected with what is VISIBLE, never on a set that could include filtered-out
  // conversations the operator cannot see.

  // visibleSelectedConvIds is the selection narrowed to what the rail is actually showing.
  const visibleSelectedConvIds = useMemo(() => {
    const visible = new Set(scopedConversations.map((c) => c.id));
    return [...convSelected].filter((id) => visible.has(id));
  }, [convSelected, scopedConversations]);

  const toggleConvSelected = useCallback((id: string) => {
    setConvSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  // selectAllVisibleConversations marks every conversation the rail is showing RIGHT NOW — which after
  // a search is exactly the matched set. A toggle, so it cannot trap the operator in a growing
  // selection.
  const selectAllVisibleConversations = useCallback(() => {
    const all = scopedConversations.map((c) => c.id);
    setConvSelected((prev) => {
      const everyMarked = all.length > 0 && all.every((id) => prev.has(id));
      return everyMarked ? new Set() : new Set(all);
    });
  }, [scopedConversations]);

  // After a bulk action the selection is dropped: leaving it ticked would let a second action land on rows
  // the operator has stopped thinking about.
  const exitConvSelectMode = useCallback(() => {
    setConvSelected(new Set());
  }, []);

  const handleBulkDeleteConvs = useCallback(async () => {
    const ids = visibleSelectedConvIds;
    if (ids.length === 0) return;
    const ok = window.confirm(
      `Delete ${ids.length} conversation${ids.length === 1 ? "" : "s"}?\n\n` +
        "Their messages are deleted with them. This cannot be undone.",
    );
    if (!ok) return;
    let failed = 0;
    for (const id of ids) {
      try {
        await deleteConv.mutateAsync(id);
        setStreams((prev) => {
          if (!(id in prev)) return prev;
          const next = { ...prev };
          delete next[id];
          return next;
        });
        if (activeConvId === id) setActiveConvId(null);
      } catch {
        failed++;
      }
    }
    if (failed > 0) {
      toast.error(`Deleted ${ids.length - failed}, ${failed} failed`, { title: "Partial delete" });
    } else {
      toast.success(`Deleted ${ids.length} conversation${ids.length === 1 ? "" : "s"}`);
    }
    exitConvSelectMode();
  }, [visibleSelectedConvIds, deleteConv, activeConvId, toast, exitConvSelectMode]);

  // Bulk MOVE TO PROJECT. The per-row control already exists (renderMoveControl); this is the same
  // operation over a set, which is what "tidy up after a search" actually needs.
  const handleBulkSetProject = useCallback(
    async (projectId: string) => {
      const ids = visibleSelectedConvIds;
      if (ids.length === 0) return;
      let failed = 0;
      for (const id of ids) {
        try {
          await setConvProject.mutateAsync({ id, projectId });
        } catch {
          failed++;
        }
      }
      if (failed > 0) {
        toast.error(`Moved ${ids.length - failed}, ${failed} failed`, { title: "Partial move" });
      } else {
        toast.success(`Moved ${ids.length} conversation${ids.length === 1 ? "" : "s"}`);
      }
      exitConvSelectMode();
    },
    [visibleSelectedConvIds, setConvProject, toast, exitConvSelectMode],
  );

  // Bulk CATEGORIZE uses the same server-backed assign the folder drag/assign already uses, so a bulk
  // assignment cannot diverge from a single one.
  const handleBulkCategorize = useCallback(
    (categoryId: string) => {
      const ids = visibleSelectedConvIds;
      if (ids.length === 0) return;
      for (const id of ids) convPrefs.assignItem(id, categoryId);
      toast.success(
        `Moved ${ids.length} conversation${ids.length === 1 ? "" : "s"} to ${categoryId ? "category" : "Uncategorized"}`,
      );
      exitConvSelectMode();
    },
    [visibleSelectedConvIds, convPrefs, toast, exitConvSelectMode],
  );

  // Build categorized conversation groups — WITHIN THE PROJECT SCOPE.
  const categorizedConversations = useMemo(() => {
    if (!conversations) return { categorized: new Map<string, string[]>(), uncategorized: [] as string[] };
    return getItemsForCategory(convPrefs.state, scopedConversations.map((c) => c.id));
  }, [scopedConversations, convPrefs.state]);

  // THE FOLDERS THIS SCOPE ACTUALLY USES.
  //
  // The operator: "In the GUI, folders are visible no matter what project you are on. This is wrong. You should
  // only see the categories/folders of the currently selected project." The sidebar rendered every category the
  // tenant has, so five folders showed on a screen scoped to "No project" — none of them empty, all of them
  // holding conversations that live in a different project.
  //
  // The RULE lives in lib/conversationProjects as a pure function, because this route component cannot be
  // rendered by the test setup — logic left inline here is logic nothing can assert. This is only the wiring:
  // the SCOPED grouping in, the folders to draw out. ALL_PROJECTS deliberately keeps every folder, so one you
  // just created is visible to drag into (creating a folder assigns no conversations).
  const visibleCategories = useMemo(
    () => categoriesForScope(convPrefs.state.categories, categorizedConversations.categorized, projectScope),
    [convPrefs.state.categories, categorizedConversations, projectScope],
  );

  // Seed existing conversations into "Software Development" once on first load
  useEffect(() => {
    if (conversations && conversations.length > 0) {
      convPrefs.ensureSeeded(conversations.map((c) => c.id));
    }
  }, [conversations]);

  // Map for quick lookup of conversations by id. Carries the server-reported
  // turn state so the sidebar can show which conversations are busy.
  const convById = useMemo(() => {
    if (!conversations) return new Map<string, Conversation>();
    return new Map(conversations.map((c) => [c.id, c]));
  }, [conversations]);

  // (groupedStream is declared ABOVE, beside `streamItems`: the transcript builder reads it.)

  // Merge durable messages with streaming items for display.
  // Durable messages are the source of truth; streaming items fill in the gap.
  const displayMessages = useMemo(() => {
    // The SAME supersession rule as the transcript above: with live items drawing the running
    // reply, the mirrored row must not be merged in beside them or the reply is drawn twice. This
    // is the scroll dep and the empty-check input, so it must agree with `transcriptBlocks`.
    const durable = dropSupersededMirror(
      messages ?? [],
      pendingReplyId,
      isStreaming,
      hasLiveTextItems(groupedStream),
    );
    if (!isStreaming || groupedStream.length === 0) return durable;
    // Build a simple merged list: durable messages + streaming items.
    return [...durable, ...groupedStream] as ChatMessage[];
  }, [messages, isStreaming, groupedStream, pendingReplyId]);

  // Stable array identity for ChatScrollContainer so unrelated ticks (such as
  // the 1s activity-verb clock) do not force a layout-reflowing scroll effect.
  const scrollItems = useMemo(
    () => [displayMessages, isThinking, optimisticUserMsg],
    [displayMessages, isThinking, optimisticUserMsg],
  );

  // Stable props for memoized MessageBubble rows so ticking or streaming only
  // re-renders the active bubble instead of every historical markdown message.
  const messageActionsDisabledReason =
    isStreaming || serverTurnInFlight
      ? "A reply is in progress — stop it or wait before removing messages"
      : undefined;
  const handleBubbleSelectOption = useCallback(
    (label: string, askId: string) => {
      if (askId) {
        if (!activeConvId) return;
        void handleAskDecision(activeConvId, askId, PermissionChoice.UNSPECIFIED, label);
      } else {
        void handleSendMessage(label);
      }
    },
    [activeConvId, handleAskDecision, handleSendMessage],
  );

  // (There was a `lastMessageId` here, used to decide whether a clarifying-question
  // card was still interactive by asking "does a later message exist?". That was right
  // while answering SENT the choice as the next user message, and became permanently
  // false once ask_user was made BLOCKING — the answer arrives as the tool RESULT and
  // nothing follows. The card now reads its own result instead, so the variable is
  // gone rather than left as a second, wrong source of truth.)

  // ---- THE PANES -------------------------------------------------------------
  //
  // `visible` is the open panes in render order, and EVERY position below is derived from it: a
  // pane's CSS order, its neighbours' move buttons, and which separator sits between which two.
  const visible = useMemo(() => visiblePanes(workspace), [workspace]);
  // Below 768px the row shows exactly one pane — the active one. Side-by-side panes on a phone is
  // two unreadable slivers, so the bar becomes a tab strip and the row becomes one pane wide.
  const showPane = useCallback(
    (id: PaneId) => (narrow ? workspace.active === id : workspace.open[id]),
    [narrow, workspace.active, workspace.open],
  );
  /**
   * rowPanes — the panes the row is ACTUALLY drawing, left to right.
   *
   * `visible` is the open set; the row is what that set looks like ON THIS SCREEN. Below 768px the
   * row is one pane wide, so every gap between two panes is off-screen and there is nothing to put
   * a handle between. Deriving the separators from THIS list — rather than from `visible` — is what
   * stops a handle being drawn for a pane the operator cannot see.
   */
  const rowPanes = useMemo<PaneId[]>(
    () => (narrow ? (showPane(workspace.active) ? [workspace.active] : []) : visible),
    [narrow, showPane, workspace.active, visible],
  );
  // The gaps in that row, derived from the list itself (see separatorPairs). ONE source, so a
  // reorder or a close can never leave a handle pointing at a pane that moved away from it.
  const rowPairs = useMemo(() => separatorPairs(rowPanes), [rowPanes]);
  const fill = fillPane(workspace);
  // The row's own measured width — the clamp denominator for every separator.
  const rowWidth = useRailWidth(workspaceRowRef);
  // Widths for THIS row: fixed panes shrink proportionally when the row is too narrow, and the
  // shrink happens HERE (at render) rather than in state, so a narrow window never destroys the
  // operator's widths. See effectiveWidths.
  const rowWidths = useMemo(() => effectiveWidths(workspace, rowWidth), [workspace, rowWidth]);

  const resolvedFileProjectId = fileProjectId || effectiveProjectId;
  const fileProjectOptions = useMemo(
    () =>
      (projects ?? [])
        .filter((p) => String(p.status) !== "PROJECT_STATUS_ARCHIVED")
        .map((p) => ({ id: p.id, title: p.name })),
    [projects],
  );

  /** chromeOf — the WorkspacePane props for a pane that IS on screen. */
  const chromeOf = (id: PaneId) => {
    const i = Math.max(0, visible.indexOf(id));
    return {
      id,
      title: PANE_LABELS[id],
      // 2i, so a separator at 2i-1 lands immediately before it. A fixed DOM order with CSS `order`
      // is what keeps a reorder from REMOUNTING a pane (see WorkspacePane.tsx).
      cssOrder: i * 2,
      // The fill pane has no fixed width: it takes whatever the fixed panes leave.
      width: id === fill ? undefined : (rowWidths[id] ?? minWidthFor(id)),
      minWidth: minWidthFor(id),
      canMoveLeft: i > 0,
      canMoveRight: i >= 0 && i < visible.length - 1,
      onMove: (dir: -1 | 1) => workspaceDispatch({ type: "move", id, dir }),
      onClose: () => workspaceDispatch({ type: "close", id }),
      onDropPane: (dragged: PaneId) => {
        setDraggingPaneId(null);
        setDragOverPaneId(null);
        workspaceDispatch({ type: "reorder", id: dragged, toIndex: i });
      },
      isDragging: draggingPaneId === id,
      isDragOver: dragOverPaneId === id,
      onDragStartPane: (dragged: PaneId) => setDraggingPaneId(dragged),
      onDragEndPane: () => {
        setDraggingPaneId(null);
        setDragOverPaneId(null);
      },
      onDragOverPane: (over: PaneId) => setDragOverPaneId(over),
      draggable: !narrow,
    };
  };

  /**
   * separatorFor — the resize handle for ONE gap of the row, derived from `rowPairs`.
   *
   * The handle never computes its own limits: it reports an absolute width and `layoutReducer`'s
   * resize case clamps it. `resizeTarget` says WHICH pane the drag drives and in which direction —
   * and it can only be right because `pair.leftId` IS this gap's real left neighbour, whatever
   * `order` says right now.
   *
   * WHY IT NEVER NAMES A PAIR ITSELF: the caller passes a pair that `separatorPairs(rowPanes)`
   * produced, so the set of handles is exactly the set of gaps on screen. A call site naming two
   * panes ("chat", "conversations") renders a handle in a gap a reorder has since moved, or none at
   * all once one of the two leaves the row — which is how the row ends up with no resize handle.
   */
  const separatorFor = (pair: SeparatorPair) => {
    const { leftId, rightId, index: i } = pair;
    const target = resizeTarget(workspace, leftId, rightId);
    const current =
      target.id === fill
        ? Math.max(
            minWidthFor(target.id),
            rowWidth -
              SEPARATOR_PX * Math.max(0, rowPanes.length - 1) -
              rowPanes.reduce(
                (sum, other) =>
                  other === target.id || other === fill
                    ? sum
                    : sum + (rowWidths[other] ?? minWidthFor(other)),
                0,
              ),
          )
        : (rowWidths[target.id] ?? minWidthFor(target.id));
    return (
      <PaneSeparator
        key={`sep-${leftId}-${rightId}`}
        cssOrder={i * 2 - 1}
        label={`Resize ${PANE_LABELS[target.id]}`}
        value={current}
        min={minWidthFor(target.id)}
        max={maxWidthFor(workspace, target.id, rowWidth)}
        startWidth={current}
        sign={target.sign}
        onResize={(width) =>
          workspaceDispatch({
            type: "resize",
            id: target.id,
            width,
            containerWidth: rowWidth,
          })
        }
      />
    );
  };

  /** renderPane — one WorkspacePane, or nothing when the pane is closed. */
  const renderPane = (id: PaneId, body: ReactNode) =>
    showPane(id) ? (
      <WorkspacePane key={id} {...chromeOf(id)}>
        {body}
      </WorkspacePane>
    ) : null;

  /**
   * projectDirFor — the bound project's own directory on the operator's disk.
   *
   * THE MARKDOWN LINK CONTRACT NEEDS IT: `file://` links and absolute paths can only be resolved
   * against a known root, and the containment check ("is this inside the project?") is meaningless
   * without one. Null when the record is missing or carries no directory — which degrades to
   * "file:// links are inert text" rather than a wrong guess.
   */
  const projectDirFor = useCallback(
    (projectId: string, list: readonly { id: string; projectDir?: string }[] | undefined) =>
      list?.find((p) => p.id === projectId)?.projectDir ?? "",
    [],
  );

  // The markdown contract for this page: any <Markdown> inside it can resolve a project-relative or
  // file:// path and open it in a pane. Provided here so the bubbles stay prop-free.
  const markdownProject = useMemo<MarkdownProjectValue | null>(
    () =>
      effectiveProjectId
        ? {
            projectId: effectiveProjectId,
            projectDir: projectDirFor(effectiveProjectId, projects),
            onOpenFile: openInFileView,
            onOpenInDesigner: openInDesignerAt,
            // Artifact .md links in the transcript open through the conversation artifact
            // endpoint (see openArtifactInDesigner). Per the plan's DECISION (revisitable),
            // the context stays null without a project, so artifact links are clickable only
            // in project-bound conversations; AUTO-OPEN works in both (the hook does not
            // depend on this context).
            onOpenArtifact: openArtifactInDesigner,
            onOpenAbsolute: openAbsoluteInDesigner,
          }
        : null,
    [
      effectiveProjectId,
      projects,
      openInFileView,
      openInDesignerAt,
      openArtifactInDesigner,
      openAbsoluteInDesigner,
    ],
  );

  return (
    <MarkdownProjectContext.Provider value={markdownProject}>
    <div className="flex flex-1 min-h-0 h-full items-stretch gap-0 min-w-0 overflow-hidden">
      {/* THE ACTIVITY BAR IS THE FIRST CHILD, and it is what makes the page a workspace rather than
          a chat with drawers: five buttons, each opening and closing its own pane. */}
      <ActivityBar
        layout={workspace}
        narrow={narrow}
        onToggle={(id) => workspaceDispatch({ type: "toggle", id })}
        onSelect={(id) => workspaceDispatch({ type: "setActive", id })}
        collapsed={activityBarCollapsed}
        onCollapsedChange={setActivityBarCollapsed}
      />

      {/* THE WORKSPACE COLUMN: the pane row on top, and the decoupled chat composer pinned at the
          bottom whenever a conversation is active so the operator can always send messages even
          with the Chat transcript pane closed (e.g. full-screen Designer). */}
      <div className="flex flex-1 min-w-0 min-h-0 flex-col">
      {/* THE PANE ROW. Panes are placed with CSS `order` and a FIXED DOM order, so reordering never
          remounts one — which would reload the Designer's iframe and drop the file tree. */}
      <div
        ref={workspaceRowRef}
        data-testid="workspace-row"
        className="relative flex flex-1 min-h-0 min-w-0 items-stretch gap-1.5 p-1.5 overflow-hidden"
      >
        {visible.length === 0 && (
          /* THE EMPTY STATE: every pane closed. It has to say so AND offer a way back, because a
             blank page with no affordance reads as a broken app rather than a closed workspace. */
          <div
            data-testid="workspace-empty"
            className="flex flex-1 flex-col items-center justify-center gap-3 px-6 text-center"
          >
            <p className="text-sm text-muted-foreground">
              All panes are closed. Open one from the bar to keep working.
            </p>
            <button
              type="button"
              // showPaneAction: with every pane closed, `active` still names a pane that is now
              // closed, so a bare `open` would open Chat while the narrow row keeps drawing nothing.
              onClick={() => workspaceDispatch(showPaneAction("chat", narrow))}
              className="rounded-md border border-border bg-accent/50 px-3 py-1.5 text-xs font-medium text-foreground hover:bg-accent"
            >
              Open Chat
            </button>
          </div>
        )}

        {/* SEPARATORS — one per gap between two adjacent panes of the row that is drawn, rendered
            here as ONE block because placement is by CSS `order`, not by DOM position. They used to
            be four hardcoded pairs interleaved with the panes; that silently lost every handle the
            moment a pane was reordered, because a pair names an adjacency the operator can change. */}
        {rowPairs.map((pair) => separatorFor(pair))}

        {renderPane(
          "files",
          <FileRail
            projectId={resolvedFileProjectId}
            open
            onClose={() => workspaceDispatch({ type: "close", id: "files" })}
            tab={fileTab}
            onTabChange={setFileTab}
            selectedPath={filePath}
            onSelectPath={setFilePath}
            layout="embedded"
            side={narrow ? "left" : "left"}
            projects={fileProjectOptions}
            onProjectChange={(pid) => {
              setFileProjectId(pid);
              setFilePath("");
            }}
            onOpenInDesigner={(p) => openInDesignerAt(p, resolvedFileProjectId)}
          />,
        )}

        {/* Main chat area — the fill pane when it is open, so it is the column that widens. */}
        {renderPane(
          "chat",
          <div className="flex h-full flex-1 flex-col min-h-0 min-w-0" data-testid="ask-chat-column">
        {!activeConvId ? (
          /* --- Greeting state: centered + header on mobile --- */
          <div className="flex flex-1 flex-col min-h-0">
            {/* Greeting header — mobile only, provides conversations affordance */}
            <div className="flex items-center justify-between border-b px-4 sm:px-6 py-3 shrink-0 gap-2 lg:hidden">
              <span className="text-sm font-medium">Ask Orchicon</span>
              <button
                ref={mobileTriggerRef}
                onClick={openMobileSheet}
                aria-label="Conversations"
                data-testid="ask-conversation-sheet-trigger-greeting"
                className="flex h-11 w-11 min-h-[44px] min-w-[44px] items-center justify-center rounded-xl glass-panel border border-black/10 dark:border-white/10 text-muted-foreground hover:text-foreground lg:hidden shrink-0"
              >
                <PanelRight aria-hidden="true" className="h-5 w-5" />
              </button>
            </div>
            <div className="flex flex-1 items-center justify-center px-4 pb-2">
            <div className="w-full max-w-3xl space-y-8">
              <div className="text-center space-y-4">
                <div className="flex justify-center">
                  <span className="inline-flex items-center gap-2 glass-panel rounded-full px-3.5 py-1.5 text-xs uppercase tracking-wider text-cyan-700 dark:text-cyan-300">
                    <span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-cyan-400 animate-pulse" />
                    Intelligent Orchestration
                  </span>
                </div>
                <h1 className="text-4xl sm:text-5xl lg:text-6xl font-extrabold tracking-tight">
                  <span className="text-foreground">Orchestrate </span>
                  <span className="bg-gradient-to-r from-cyan-400 via-sky-300 to-indigo-300 bg-clip-text text-transparent">with intention</span>
                </h1>
                <p className="text-lg text-slate-600 dark:text-slate-400 max-w-2xl mx-auto font-light leading-relaxed text-balance">
                  Ask Orchicon anything. Plan, execute, and govern with real-time clarity and thin control.
                </p>
              </div>
               <ChatInputField
                onSend={async (text, attachments) => {
                  // Create a conversation first, then send via the streaming
                  // helper directly (avoids the stale-closure on handleSendMessage).
                  try {
                    const conv = await createConv.mutateAsync({
                      mode: localMode,
                      // The model chosen on the hero, if any — this is what makes
                      // the chip work before a conversation exists.
                      modelRef: pendingModel,
                      // The project chosen on the composer pill, falling back to the sidebar's scope — so a
                      // new conversation is filed in the workspace the operator picked, or the one they are
                      // looking at. An unscoped, unpicked view creates unassigned, exactly as before.
                      projectId: effectiveProjectId,
                    });
                    if (conv?.id) {
                      // Consumed by THIS conversation; a later new chat starts
                      // from the tenant default again rather than silently
                      // inheriting a one-off choice.
                      setPendingModel("");
                      setActiveConvId(conv.id);
                      const ok = await sendStreaming(conv.id, text, attachments);
                      if (!ok) {
                        copyTextToClipboard(text);
                      }
                      return ok;
                    }
                  } catch {
                    toast.error("Failed to create conversation", {
                      title: "Error",
                    });
                  }
                  return false;
                }}
                onStop={handleStopStreaming}
                isStreaming={isStreaming}
                placeholder="Ask Orchicon Anything..."
                mode={localMode}
                onModeChange={handleModeChange}
                projectOptions={composerProjectOptions}
                projectId={effectiveProjectId}
                onProjectChange={handleComposerProjectChange}
                convId={activeConvId}
                modelRef={askModel}
                onModelChange={handleAskModelChange}
              />
            </div>
            </div>
          </div>
        ) : (
          /* --- Active conversation: scroll + pinned input --- */
          <div className="flex flex-1 flex-col min-h-0">
            {/* Chat header */}
            <div className="flex items-center justify-between border-b px-4 sm:px-6 py-3 shrink-0 gap-2">
              <div className="flex items-center gap-2 min-w-0">
                <button
                  ref={mobileTriggerRef}
                  onClick={openMobileSheet}
                  aria-label="Conversations"
                  data-testid="ask-conversation-sheet-trigger"
                  className="flex h-11 w-11 min-h-[44px] min-w-[44px] items-center justify-center rounded-xl glass-panel border border-black/10 dark:border-white/10 text-muted-foreground hover:text-foreground lg:hidden shrink-0"
                >
                  <PanelRight aria-hidden="true" className="h-5 w-5" />
                </button>
                {/* THE WORKBENCH TOGGLE IS GONE ON PURPOSE. There used to be one button
                    per rail, then one for the unified rail; now the far-left ActivityBar
                    opens each pane individually, so a second control for the same thing
                    would be a second source of truth. The MOD+SHIFT+E chord still works
                    (see `toggleWorkbench`) and is still announced here for discoverability. */}
                <span
                  className="sr-only"
                  aria-keyshortcuts={FILE_RAIL_ARIA_KEYSHORTCUTS}
                  data-testid="ask-workbench-chord-hint"
                >
                  {`Toggle File View and Chat (${FILE_RAIL_CHORD_HINT})`}
                </span>
                <h2 className="text-sm font-medium truncate">
                  {activeConv?.title || "Ask Orchicon"}
                </h2>
                {/* THE MODE THIS CONVERSATION IS ACTUALLY IN.
                    This pill read "Brainstorm" on every conversation whatever its real mode — one of three
                    places carrying the same hardcoded single-mode assumption (lib/conversationModes.ts makes
                    the list one thing now). It is worth fixing rather than leaving as a cosmetic oddity: the
                    mode is ENFORCED by the platform, so in Brainstorm and Quick Work the work tools are refused
                    while Iteration refuses nothing, which makes a pill that names the wrong mode a statement
                    about what this conversation can DO, not just a mislabel. */}
                <span
                  className="shrink-0 inline-flex items-center gap-1 rounded-full bg-violet-100 px-2 py-0.5 text-[10px] font-medium text-violet-700 dark:bg-violet-900/30 dark:text-violet-300"
                  title={conversationModeMeta(localMode)?.blurb}
                >
                  <ModeIcon mode={localMode} className="h-2.5 w-2.5" />
                  {conversationModeLabel(localMode)}
                </span>
                {/* The model answering this conversation.
                    "No model configured" is its own state, and it is NOT a model name: there is no
                    last-resort model any more, because every candidate could only fail (a legacy ref
                    inferred the opencode adapter, and the free tier refuses any client but opencode
                    itself). Saying so is a prompt the operator can act on; naming a model that cannot
                    dispatch is an error they cannot. */}
                <span
                  className={cn(
                    "shrink-0 max-w-[220px] truncate inline-flex items-center rounded-md px-2 py-0.5 font-mono text-[10px]",
                    isUsingFallbackModel
                      ? "bg-amber-100 text-amber-800 dark:bg-amber-900/30 dark:text-amber-300"
                      : "bg-muted text-muted-foreground",
                  )}
                  title={
                    isUsingFallbackModel
                      ? "No Ask Orchicon model is configured — pick one here, or set a default in Settings → Defaults."
                      : "The model answering this conversation"
                  }
                >
                  {isUsingFallbackModel ? NO_MODEL_CONFIGURED_LABEL : effectiveModel}
                </span>
              </div>
              <div className="flex items-center gap-2 shrink-0">
                {/* This conversation's active session grants, with revoke.
                    Small and discoverable rather than prominent: it is a short
                    list, and most of the time it is empty. */}
                <SessionGrants conversationId={activeConvId ?? ""} />
                {/* This conversation's OWN MCP servers + skill files, the exact
                    sibling of the Grants disclosure above. One MCP surface for
                    every scope (MCPServersPanel). */}
                <ConversationScopeDisclosure conversationId={activeConvId ?? ""} />
                <Button variant="ghost" size="sm" onClick={handleNewChat}>
                  <Plus aria-hidden="true" className="h-4 w-4" />
                </Button>
              </div>
            </div>

            {/* Fallback-model warning: no Ask Orchicon model is configured,
                so the server is answering with the free fallback model. That
                model is rate-limited and is the #1 cause of a stuck turn —
                surfacing it turns a confusing "Orchicon is thinking" into an
                actionable "your model config is missing".
                (There is no fallback model any more: see NO_MODEL_CONFIGURED_LABEL.) */}
            {isUsingFallbackModel && (
              <div className="flex items-start gap-2 border-b border-amber-300/40 bg-amber-50/60 px-6 py-2 text-xs text-amber-800 dark:border-amber-900/40 dark:bg-amber-950/20 dark:text-amber-300">
                <RefreshCw aria-hidden="true" className="mt-0.5 h-3 w-3 shrink-0" />
                <span className="min-w-0 [overflow-wrap:anywhere]">
                  No Ask Orchicon model is configured.{" "}
                  <button
                    type="button"
                    // The chip is the control; pointing at it is not enough when the operator is
                    // reading a banner at the other end of the composer. This opens the same picker
                    // by clicking the chip for them.
                    onClick={() =>
                      document
                        .querySelector<HTMLButtonElement>('[data-testid="ask-model-chip"]')
                        ?.click()
                    }
                    className="font-medium underline underline-offset-2 hover:no-underline"
                  >
                    Choose a model
                  </button>{" "}
                  from the chip beside the message box, or set a default in Settings
                  → Defaults → “Default Ask Orchicon model”. A message sent without
                  one is refused — the native “orchicon” adapter needs nothing
                  installed.
                </span>
              </div>
            )}

            {/* Transcript search: filter the conversation's messages and step the
                matches. The status/steppers stay hidden until a query is typed
                (see TranscriptSearchBar). */}
            <TranscriptSearchBar
              query={searchQuery}
              onQueryChange={(q) => {
                setSearchQuery(q);
                setActiveMatch(0);
              }}
              matchCount={searchMatchCount}
              total={transcriptSlots.length}
              inputRef={searchInputRef}
              onNext={() =>
                setActiveMatch((i) => (searchMatchCount ? (i + 1) % searchMatchCount : 0))
              }
              onPrev={() =>
                setActiveMatch((i) =>
                  searchMatchCount ? (i - 1 + searchMatchCount) % searchMatchCount : 0,
                )
              }
              onClear={() => {
                setSearchQuery("");
                setActiveMatch(0);
              }}
              // Escape clears the query and hands the keyboard back to the composer,
              // so abandoning a search puts the cursor where the operator types next.
              onEscape={() => {
                setSearchQuery("");
                setActiveMatch(0);
                composerInputRef.current?.focus();
              }}
            />

            {/* Messages — auto-stick scroll */}
            <ChatScrollContainer items={scrollItems}>
              <div className="space-y-4 px-6 py-6">
                {msgsLoading && (
                  <p className="text-center text-sm text-muted-foreground">
                    Loading messages...
                  </p>
                )}
                {!msgsLoading &&
                  displayMessages.length === 0 &&
                  !optimisticUserMsg && (
                    <div className="text-center text-sm text-muted-foreground py-8">
                      Start a conversation by typing a message below.
                    </div>
                  )}

                {/* THE TRANSCRIPT, WITH THE CONSENT CARDS IN IT.
                    A card used to be a separate list rendered AFTER every
                    message, so a settled card sat pinned to the bottom of the
                    conversation forever. The operator: "the permission blocks in
                    the GUI are still remaining at the bottom at the end of a
                    turn which makes no sense. They should be in the conversation
                    and move up just like any other conversation block."

                    So the messages and the asks are merged into ONE time-ordered
                    sequence and rendered together: a card sits between the
                    messages it happened between, and moves up as the conversation
                    grows, exactly like anything else. */}
                {/* NO MATCHES: an explicit empty state, so a filter that finds
                    nothing cannot read as a broken or empty conversation. */}
                {searchActive && searchMatchCount === 0 && (
                  <div
                    data-testid="transcript-search-empty"
                    className="py-8 text-center text-sm text-muted-foreground"
                  >
                    No matches
                  </div>
                )}
                {(!searchActive || searchMatchCount > 0) &&
                  visibleSlots.map((slot, matchIdx) => {
                    const block = slot.block as TranscriptBlock;
                    const key = slot.isAsk
                      ? `ask:${(slot.block as AskItem).key}`
                      : block.kind === "optimistic"
                        ? "optimistic"
                        : `msg:${(slot.block as { kind: "message"; message: { id: string } }).message.id}`;
                    return (
                      // The wrapper carries the match ref/geometry so next/prev can
                      // scroll to THIS match (and it keeps the bubbles' own layout,
                      // which the space-y-4 parent provides per direct child).
                      <div
                        key={key}
                        ref={(el) => {
                          searchMatchRefs.current[matchIdx] = el;
                        }}
                        data-transcript-match={matchIdx}
                      >
                        {slot.isAsk ? (
                          <ConsentAskCard
                            ask={(slot.block as AskItem).ask}
                            outcome={(slot.block as AskItem).outcome}
                            busy={!!askInFlight[(slot.block as AskItem).ask.askId]}
                            onDecide={(choice) =>
                              void handleAskDecision(
                                activeConvId!,
                                (slot.block as AskItem).ask.askId,
                                choice,
                              )
                            }
                            // A QUESTION's answer is CONTENT (see ConsentAskCard): it becomes
                            // the ask_user tool result and resumes the PAUSED turn, so it goes
                            // as `answer` with no permission choice.
                            onAnswer={(text) =>
                              void handleAskDecision(
                                activeConvId!,
                                (slot.block as AskItem).ask.askId,
                                PermissionChoice.UNSPECIFIED,
                                text,
                              )
                            }
                            onEscape={() =>
                              void handleAskDecision(
                                activeConvId!,
                                (slot.block as AskItem).ask.askId,
                                PermissionChoice.DENY,
                              )
                            }
                          />
                        ) : block.kind === "optimistic" ? (
                          // The echo is not durable yet, so it carries the moment it was SENT (the same
                          // Date.now() the block was stamped with) — which is what the operator wants to see
                          // while the send is in flight anyway.
                          <UserBubble text={block.text} source="you" at={block.at} />
                        ) : (
                          <MessageBubble
                            convId={activeConvId ?? ""}
                            message={block.message}
                            at={block.at || undefined}
                            onRetry={handleRetry}
                            // ANSWERING A RECORDED CARD IS A REPLY, not a message. It goes through the
                            // SAME handler the consent card uses (handleAskDecision →
                            // replyPermissionAsk), because only that replaces the awaiting marker — the
                            // card's only durable state. Sending the label as an ordinary message left
                            // the marker in place, so the card stayed open to every other client and
                            // came back on the next reload: "I answer it and it asks again".
                            onSelectOption={handleBubbleSelectOption}
                            highlight={searchQuery}
                            // The per-message edit menu. Offered only when no turn is running: the server
                            // refuses a delete then, because the reply is being written as it streams.
                            onMessageAction={handleMessageAction}
                            actionsDisabledReason={messageActionsDisabledReason}
                            // The in-flight row's card is drawn after the live text instead (see
                            // liftedCard): inside this row it would be stranded mid-reply.
                            cardLifted={
                              !!liftedCard &&
                              block.kind === "message" &&
                              block.message.id === pendingReplyId
                            }
                            // AND ITS PROSE IS LIFTED TOO, but only while the live stream is drawing
                            // the same text — otherwise the reply appears twice (see
                            // mirrorRowProseLifted). The row stays for its tool calls and card.
                            proseLifted={
                              block.kind === "message" &&
                              mirrorRowProseLifted(block.message, pendingReplyId, isStreaming, liveItemsPresent)
                            }
                          />
                        )}
                      </div>
                    );
                  })}

                {/* THE TRAILING LIVE SECTION IS A FALLBACK, NOT THE NORM.
                    Now that the live reply is anchored into the transcript (see durableMessages), drawing it
                    here as well would show it twice — so this renders only when the anchor did NOT take,
                    which happens when the pending row has not arrived from the poll yet. Reasoning and error
                    chunks have no transcript block, so they still only appear here; that is why this is
                    gated on `!anchored.inserted` rather than deleted outright. */}
                {!searchActive &&
                  isStreaming &&
                  !anchored.inserted &&
                  groupedStream.map((item) => {
                    switch (item.kind) {
                      case "text":
                        return (
                          // A LIVE block carries the CLIENT's arrival instant (the stream has no timestamp),
                          // which is the honest answer to "when did this appear" for text still being written.
                          // It is not the server's createdAt — that lands on the row at finalize, and this
                          // block is replaced by the row once it does.
                          <AssistantBubble
                            key={item.key}
                            text={item.text}
                            at={item.at}
                          />
                        );
                      case "reasoning":
                        return (
                          <ReasoningBubble
                            key={item.key}
                            text={item.text}
                            streaming={isStreaming}
                          />
                        );
                      case "error":
                        return (
                          <ErrorBubble key={item.key} text={item.text} />
                        );
                      default:
                        return null;
                    }
                  })}

                {/* THE OPEN QUESTIONS — last, after the live text and every block, because a question comes
                    after the information it is about. See openAsks: a PENDING ask is the live end of the
                    conversation (the turn is parked on it), so it is drawn where the newest thing goes, while
                    a settled record stays interleaved where it happened. */}
                {!searchActive &&
                  openAsks.map((a) => (
                    <div key={`open-ask:${a.key}`} data-testid="ask-card-open">
                      <ConsentAskCard
                        ask={a.ask}
                        outcome={null}
                        busy={!!askInFlight[a.ask.askId]}
                        onDecide={(choice) =>
                          void handleAskDecision(activeConvId!, a.ask.askId, choice)
                        }
                        onAnswer={(text) =>
                          void handleAskDecision(
                            activeConvId!,
                            a.ask.askId,
                            PermissionChoice.UNSPECIFIED,
                            text,
                          )
                        }
                        onEscape={() =>
                          void handleAskDecision(activeConvId!, a.ask.askId, PermissionChoice.DENY)
                        }
                      />
                    </div>
                  ))}

                {/* THE LIFTED CARD — after the live text, because that is where the operator expects the
                    thing they are being asked to answer. See liftedCard for why it cannot live inside the
                    row that records it while a reply is still streaming. */}
                {liftedCard && (
                  <div data-testid="ask-card-live">
                    <AskCard
                      question={liftedCard.question}
                      options={liftedCard.options}
                      allowOther={liftedCard.allowOther}
                      answered={liftedCard.answered}
                      answer={liftedCard.answer}
                      error={liftedCard.error}
                      // THE SAME REPLY PATH AS EVERY OTHER ASK CARD — see the in-row card above.
                      // The lifted copy is the one the operator actually clicks during a live turn,
                      // so leaving it on the plain send would have been the one place the bug stayed.
                      onSelect={(label) =>
                        liftedCard.id
                          ? void handleAskDecision(
                              activeConvId!,
                              liftedCard.id,
                              PermissionChoice.UNSPECIFIED,
                              label,
                            )
                          : handleSendMessage(label)
                      }
                    />
                  </div>
                )}

                {/* THE ACTIVITY LINE — for the WHOLE turn, not only before the first token.
                    The operator, on the old rule: "After the initial 'Orchicon is thinking...',
                    streaming started and the 'Orchicon is thinking...' went away and never came
                    back." What they lost was the only signal that the stream is ALIVE, and
                    mid-reply is exactly when it matters: a long tool call, a slow provider and a
                    stalled socket look identical from the outside, and with the line gone nothing
                    on screen changes until the reply finishes.

                    The verb ROTATES, indexed on the SERVER's clock: activityVerb takes the last
                    heartbeat's server_time_unix_ms plus only the delta since we received it, so two
                    clients draw the same word for the same server time and a skewed local clock
                    cannot change it. Before the first heartbeat (serverTimeMs === null) the stamp is
                    0 and the selector returns the list's first word — the line is never empty.

                    THE DECISION LIVES IN @/lib/ask-activity-notice, NOT HERE. This route cannot be
                    rendered by the test setup, so logic left inline is logic nothing can assert —
                    the same reason lib/conversationProjects owns the folder-scope rule. It is
                    rendered BELOW the transcript and ABOVE the reconnecting banner, which is the
                    TUI's own order (transcriptStatusLine: reconnecting › disconnected › activity),
                    and activityLineFor returns null while reconnecting so the banner keeps its slot. */}
                {activityLine !== null && (
                  <ActivityLine
                    text={activityLine}
                    announcement={activityAnnouncement}
                    fallbackModel={isUsingFallbackModel ? effectiveModel : null}
                    containerRef={activityLineRef}
                  />
                )}

                {/* Reconnecting notice — the acked turn's socket dropped but
                    the detached collector keeps running server-side. The Stop
                    button + interject input stay available and the poll
                    resolves completion. Shown only while the server confirms
                    the turn is genuinely progressing; when the turn is
                    stalled/wedged (turnProgressing false) the UI reports an
                    accurate stalled state instead of "still working". */}
                {isStreaming && reconnecting && (
                  <div className="flex flex-col items-center gap-1">
                    <p className="text-xs text-muted-foreground">
                      {turnProgressing
                        ? "Connection interrupted — still working… Output continues below. You can interject or stop this reply."
                        : "Turn stalled — the model stopped responding. You can stop this reply and try again."}
                    </p>
                    {/* Live "last activity Ns ago" ticker from the server's
                        turn_last_activity_at (refreshed by the 3s conversations
                        poll) so a re-attached turn proves it is alive — a long,
                        quiet model run looks hung without this. */}
                    {turnProgressing && turnLastActivityAt && (
                      <p
                        className="text-[11px] text-muted-foreground/70"
                        data-testid="turn-last-activity"
                      >
                        Last activity{" "}
                        {formatElapsed(
                          (liveNow - turnLastActivityAt.toDate().getTime()) /
                            1000,
                        )}{" "}
                        ago
                      </p>
                    )}
                  </div>
                )}

                <div className="h-4" />
              </div>
            </ChatScrollContainer>
          </div>
        )}
          </div>,
        )}
        {/* Conversations — was a fixed 288px aside outside the row; it is now a pane like the
            other four, which is what makes the row five things the operator can arrange. */}
        {renderPane(
          "conversations",
          <aside
            id="conversation-history-panel"
            data-testid="conversation-history-panel"
            className="flex h-full w-full flex-col overflow-hidden glass-panel"
          >
          {/* THE HEADER IS TWO ROWS, and that is a FIX rather than a style choice.
              The panel is w-72 (288px) with 14px of padding, so it has 260px of content — and this row was
              carrying a title, a scope dropdown AND three 44px buttons, which needs roughly 410. `justify-between`
              then pushed the last control past the panel's `overflow-hidden` edge. The operator: "the new folder
              icon is cut off."
              Two things make the room. The buttons are 32px rather than 44px targets, which is safe because THIS
              ASIDE IS `hidden lg:flex` — it only exists at desktop widths, and the mobile sheet has its own
              header that keeps its 44px targets for touch. And the scope dropdown gets a row of its own, which is
              what it deserves: it is the workspace picker, and a project name is worth far more legible than
              truncated into whatever sliver the title left. */}
          <div className="p-3.5 border-b border-black/10 dark:border-white/10 shrink-0 flex flex-col gap-2">
            <div className="flex items-center gap-2">
              <div className="flex min-w-0 flex-1 items-center space-x-2 text-muted-foreground">
                <MessageSquare aria-hidden="true" className="w-4 h-4 shrink-0 text-cyan-700 dark:text-cyan-400" />
                <span className="truncate text-xs font-semibold uppercase tracking-wider">Conversations</span>
              </div>
              <div className="flex shrink-0 items-center gap-0.5">
                <button
                  onClick={() => setFolderDialogOpen(true)}
                  className="flex h-8 w-8 items-center justify-center text-muted-foreground hover:text-foreground hover:bg-accent rounded-md transition"
                  title="New folder"
                  aria-label="New folder"
                >
                  <FolderPlus aria-hidden="true" className="w-4 h-4" />
                </button>
                <Link
                  to="/ask-orchicon"
                  search={{ conversationId: undefined } as never}
                  onClick={(e: React.MouseEvent) => { e.preventDefault(); handleNewChat(); }}
                  className="flex h-8 w-8 items-center justify-center text-muted-foreground hover:text-foreground hover:bg-accent rounded-md transition"
                  title="New Chat"
                  aria-label="New conversation"
                >
                  <Plus aria-hidden="true" className="w-4 h-4" />
                </Link>
              </div>
            </div>
            {/* THE PROJECT SCOPE DROPDOWN. The operator: "a dropdown at the top of the conversation bar that
                allows you to pick a project, and then under that project you would only see THAT PROJECT'S
                Conversations and Categories. Projects are WORKSPACES essentially." Full width, on its own row,
                so the project name is readable. */}
            <ProjectScopeSelect
              fullWidth
              options={projectScopeOptions}
              value={projectScope}
              onChange={setProjectScope}
            />
          </div>
          {/* RAIL SEARCH + SELECT. The search box narrows the list by title and last-message
              preview; select mode then turns the narrowed list into a bulk target, which is what makes
              "delete every conversation named like this" one gesture instead of N. */}
          <div className="space-y-1.5 px-2 pb-2">
            <div className="relative">
              <Search aria-hidden="true" className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input
                value={convSearch}
                onChange={(e) => setConvSearch(e.target.value)}
                placeholder="Filter conversations…"
                aria-label="Filter conversations by title or last message"
                className="h-8 pl-7 pr-7 text-xs"
              />
              {convSearch !== "" && (
                <button
                  onClick={() => setConvSearch("")}
                  aria-label="Clear the conversation filter"
                  className="absolute right-1 top-1/2 flex h-6 w-6 -translate-y-1/2 items-center justify-center rounded text-muted-foreground hover:bg-accent hover:text-foreground"
                >
                  <X aria-hidden="true" className="h-3.5 w-3.5" />
                </button>
              )}
            </div>

            {/* SELECT ALL — a checkbox, not a mode. There is no "Select mode" to enter and leave: every
                row always carries its own checkbox, so selecting is just clicking one. This box does the
                same thing for every conversation the search is currently showing. */}
            <div className="flex items-center justify-between gap-2 px-0.5">
              <label className="flex cursor-pointer items-center gap-2 text-[11px] text-muted-foreground">
                <input
                  type="checkbox"
                  aria-label="Select all conversations currently shown"
                  checked={
                    scopedConversations.length > 0 &&
                    scopedConversations.every((c) => convSelected.has(c.id))
                  }
                  // Tri-state look would need a ref; the count beside it already says "some".
                  onChange={selectAllVisibleConversations}
                />
                Select all
                {convSearch.trim() !== "" && scopedConversations.length > 0 && (
                  <span className="text-muted-foreground/70">
                    ({scopedConversations.length} shown)
                  </span>
                )}
              </label>
              {visibleSelectedConvIds.length > 0 && (
                <span className="text-[11px] font-medium text-foreground">
                  {visibleSelectedConvIds.length} selected
                </span>
              )}
            </div>

            {/* THE BULK ACTIONS APPEAR ONLY WHEN SOMETHING IS SELECTED, so the rail stays quiet until
                there is something to act on. */}
            {visibleSelectedConvIds.length > 0 && (
              <div className="space-y-1.5 rounded-md border border-border/60 p-1.5">
                {/* THE TWO DROPDOWNS SHARE ONE LINE — they are the same kind of choice (where does this
                    go), and stacking them made a three-row block for what is two decisions. */}
                <div className="flex items-center gap-1">
                  <select
                    aria-label="Move the selected conversations to a project"
                    className="h-7 min-w-0 flex-1 rounded border border-border/60 bg-transparent px-1 text-[11px]"
                    value=""
                    onChange={(e) => {
                      if (e.target.value === "__pick__") return;
                      handleBulkSetProject(e.target.value);
                    }}
                  >
                    <option value="__pick__">Move to project…</option>
                    <option value="">No project</option>
                    {(projects ?? [])
                      .filter((p) => String(p.status) !== "PROJECT_STATUS_ARCHIVED")
                      .map((p) => (
                        <option key={p.id} value={p.id}>
                          {p.name}
                        </option>
                      ))}
                  </select>
                  <select
                    aria-label="Move the selected conversations to a category"
                    className="h-7 min-w-0 flex-1 rounded border border-border/60 bg-transparent px-1 text-[11px]"
                    value=""
                    onChange={(e) => {
                      if (e.target.value === "__pick__") return;
                      handleBulkCategorize(e.target.value);
                    }}
                  >
                    <option value="__pick__">Categorize…</option>
                    <option value="">Uncategorized</option>
                    {convPrefs.state.categories.map((cat) => (
                      <option key={cat.id} value={cat.id}>
                        {cat.name}
                      </option>
                    ))}
                  </select>
                </div>
                {/* DELETE LAST, full width and clearly destructive: it is the irreversible one, so it
                    must not sit first where a stray click lands. */}
                <Button
                  size="sm"
                  variant="destructive"
                  className="h-7 w-full justify-center text-[11px]"
                  onClick={handleBulkDeleteConvs}
                >
                  <Trash2 aria-hidden="true" className="mr-1 h-3 w-3" />
                  Delete {visibleSelectedConvIds.length} conversation
                  {visibleSelectedConvIds.length === 1 ? "" : "s"}
                </Button>
              </div>
            )}
          </div>

          <div className="flex-1 overflow-y-auto p-2 space-y-1">
          {convsLoading && (
            <p className="text-xs text-center text-muted-foreground py-4">
              Loading...
            </p>
          )}
          {!convsLoading && scopedConversations.length === 0 && (
            <p className="text-xs text-center text-muted-foreground py-4">
              {projectScope === ALL_PROJECTS
                ? "No conversations yet"
                : `No conversations in ${scopeLabel(projectScope, projectScopeOptions)}`}
            </p>
          )}

          <DndContext
            sensors={dndSensors}
            collisionDetection={pointerWithin}
            onDragStart={handleDragStart}
            onDragOver={handleDragOver}
            onDragEnd={handleDragEnd}
            onDragCancel={handleDragCancel}
          >
            <SortableContext
              items={scopedConversations.map((c) => c.id)}
              strategy={verticalListSortingStrategy}
            >
              {/* THE CATEGORY FOLDERS, WITHIN THE SELECTED PROJECT. The operator: "a conversation would belong
                  to a project and inside the project it would still have the normal categories we had before."
                  These folders are the SAME machinery as before — the only thing that changed is that they now
                  receive the SCOPED set of conversations, so each holds only this project's chats.
                  AND THE LIST IS SCOPE-FILTERED, not the full category set: a folder holding nothing in this
                  workspace is not part of it. See visibleCategories. */}
              {visibleCategories.map((category) => {
                const folderConvIds = categorizedConversations.categorized.get(category.id) ?? [];
                const isCollapsed = convPrefs.collapsed.has(category.id);
                const isOver = overFolderId === category.id;
                const isRenaming = renamingFolderId === category.id;

                return (
                  <FolderItem
                    key={category.id}
                    id={category.id}
                    name={category.name}
                    isCollapsed={isCollapsed}
                    isOver={isOver}
                    isRenaming={isRenaming}
                    renameValue={folderRenameValue}
                    renameInputRef={folderRenameInputRef}
                    onToggle={() => convPrefs.toggleCollapsed(category.id)}
                    onStartRename={() => startRenameFolder(category.id, category.name)}
                    onSaveRename={() => saveRenameFolder(category.id)}
                    onCancelRename={cancelRenameFolder}
                    onRenameChange={setFolderRenameValue}
                    onDelete={() => convPrefs.deleteCategory(category.id)}
                    convIds={folderConvIds}
                    convById={convById}
                    activeConvId={activeConvId}
                    renamingConvId={renamingConvId}
                    convRenameValue={renameValue}
                    convRenameInputRef={renameInputRef}
                    onSelectConv={setActiveConvId}
                    onStartRenameConv={startRenameConv}
                    onSaveRenameConv={saveRenameConv}
                    onCancelRenameConv={cancelRenameConv}
                    onRenameConvChange={setRenameValue}
                    onDeleteConv={handleDeleteConv}
                    onStopConv={handleStopConversation}
                    activeDragId={activeDragId}
                    renderMoveControl={renderMoveControl}
                    runningIds={runningIds}
                    selectedConvIds={convSelected}
                    toggleConvSelected={toggleConvSelected}
                  />
                );
              })}

              {/* Uncategorized section — drop target for removing assignments */}
              <UncategorizedDropZone
                id="__uncategorized__"
                convIds={categorizedConversations.uncategorized}
                convById={convById}
                activeConvId={activeConvId}
                renamingConvId={renamingConvId}
                renameValue={renameValue}
                renameInputRef={renameInputRef}
                onSelectConv={setActiveConvId}
                onStartRenameConv={startRenameConv}
                onSaveRenameConv={saveRenameConv}
                onCancelRenameConv={cancelRenameConv}
                onRenameConvChange={setRenameValue}
                onDeleteConv={handleDeleteConv}
                onStopConv={handleStopConversation}
                activeDragId={activeDragId}
                isOver={overFolderId === "__uncategorized__"}
                hasFolders={visibleCategories.length > 0}
                renderMoveControl={renderMoveControl}
                runningIds={runningIds}
                selectedConvIds={convSelected}
                toggleConvSelected={toggleConvSelected}
              />
            </SortableContext>
            <DragOverlay dropAnimation={null}>
              {activeDragId ? (
                <div className="rounded-md bg-background border shadow-md px-3 py-2 text-sm text-foreground max-w-[200px] truncate">
                  {conversationDisplayTitle({ title: convById.get(activeDragId)?.title })}
                </div>
              ) : null}
            </DragOverlay>
          </DndContext>
        </div>
          <div className="p-2 border-t border-black/10 dark:border-white/10 bg-black/[0.03] dark:bg-slate-900/30 shrink-0">
            <button
              onClick={handleNewChat}
              className="w-full flex items-center justify-center space-x-2 py-1.5 px-3 rounded-xl bg-accent/50 hover:bg-accent text-muted-foreground hover:text-foreground text-xs font-medium transition border border-border/50"
            >
              <History aria-hidden="true" className="w-3.5 h-3.5 text-muted-foreground" />
              <span>View All History</span>
            </button>
          </div>
          </aside>,
        )}

        {renderPane(
          "designer",
          <DesignerCanvas
            asset={designerAsset}
            projectId={effectiveProjectId ?? ""}
            onSendNote={sendDesignerNote}
            onNotice={(message, kind) => useToastStore.getState().push({ kind, message })}
            onOpenAbsolutePath={(path) => {
              // A PATH INSIDE A REGISTERED PROJECT BECOMES A PROJECT ASSET.
              //
              // The project routes are the better ones when the file is in a project: they
              // are contained by construction and they resolve to the project's OWN text
              // reader, so a .md opens as a document rather than being handed to the
              // raster decoder. Only a path outside every project takes the absolute door
              // — which is what that door is for.
              const owner = ownerProjectOfAbsolutePath(path, projects);
              if (owner) {
                setManualAsset({ source: "project", projectId: owner.id, path: owner.rel });
              } else {
                setManualAsset({ source: "absolute", path });
              }
              workspaceDispatch(showPaneAction("designer", narrow));
            }}
          />,
        )}

        {renderPane(
          "diffs",
          <DiffSidebar
            open
            onClose={() => workspaceDispatch({ type: "close", id: "diffs" })}
            ownerKind="ask_conversation"
            ownerId={activeConvId ?? ""}
            isLive={isStreaming}
            title="Diff"
            tab={diffTab}
            onTabChange={setDiffTab}
            selectedPath={diffPath}
            onSelectPath={setDiffPath}
            embedded
          />,
        )}
      </div>

      {/* Persistent decoupled chat composer — stays at the bottom even when the Chat transcript pane is closed */}
      {activeConvId && (
        <div className="shrink-0 border-t bg-background/80 backdrop-blur-sm pb-2">
          <ChatInputField
            onSend={handleSendMessage}
            onStop={handleStopStreaming}
            isStreaming={isStreaming}
            pendingReplyId={streams[activeConvId]?.pendingReplyId ?? null}
            textareaRef={composerInputRef}
            placeholder="Ask Orchicon Anything..."
            mode={localMode}
            onModeChange={handleModeChange}
            projectOptions={composerProjectOptions}
            projectId={effectiveProjectId}
            onProjectChange={handleComposerProjectChange}
            fullsend={activeConversationFullsend(activeConvId, conversations, activeConv)}
            onFullsendChange={handleFullsendChange}
            convId={activeConvId}
            modelRef={askModel}
            onModelChange={handleAskModelChange}
            restoreDraft={restoreDraft}
            onCompact={handleCompactConversation}
            compacting={compactConv.isPending}
          />
        </div>
      )}
      </div>

      {/* Mobile conversation sheet — route-scoped, lg:hidden per ADR-M10-01 */}
      {mobileSheetOpen && (
        <div className="fixed inset-0 z-50 lg:hidden" role="dialog" aria-modal="true" aria-label="Conversations">
          <div className="absolute inset-0 bg-black/50" onClick={closeMobileSheet} aria-hidden="true" />
          <div className="absolute inset-y-0 right-0 w-[85vw] max-w-[360px] h-[100dvh] max-h-[100dvh] pb-[env(safe-area-inset-bottom,0px)] glass-panel rounded-l-2xl flex flex-col overflow-hidden border border-black/10 dark:border-white/10 shadow-2xl animate-in slide-in-from-right duration-200">
            <div className="p-3.5 border-b border-black/10 dark:border-white/10 flex items-center justify-between shrink-0">
              <div className="flex items-center space-x-2 text-muted-foreground">
                <MessageSquare aria-hidden="true" className="w-4 h-4 text-cyan-700 dark:text-cyan-400" />
                <span className="text-xs font-semibold uppercase tracking-wider">Conversations</span>
              </div>
              <div className="flex items-center space-x-1">
                {/* The mobile sheet is the SAME surface as the desktop panel, so it gets the same scope
                    control — otherwise a phone user would see every project's conversations at once and no way
                    to narrow them. "All projects" is dropped here: the sheet is narrow, and its purpose is to
                    put you in ONE project, so the unassigned scope stands in for it. */}
                <ProjectScopeSelect
                  options={projectScopeOptions.filter((o) => o.value !== ALL_PROJECTS)}
                  value={projectScope === ALL_PROJECTS ? "" : projectScope}
                  onChange={setProjectScope}
                  label="Project workspace"
                />
                {/* Mirrored here so a phone user can reach the open
                    conversation's MCP servers + skill files too — the desktop
                    header control is off-screen in the sheet layout. */}
                <ConversationScopeDisclosure conversationId={activeConvId ?? ""} />
                <button onClick={() => setFolderDialogOpen(true)} className="flex h-11 w-11 min-h-[44px] min-w-[44px] items-center justify-center text-muted-foreground hover:text-foreground hover:bg-accent rounded-md transition" title="New folder" aria-label="New folder"><FolderPlus aria-hidden="true" className="w-4 h-4" /></button>
                <button onClick={() => { setMobileSheetOpen(false); handleNewChat(); }} className="flex h-11 w-11 min-h-[44px] min-w-[44px] items-center justify-center text-muted-foreground hover:text-foreground hover:bg-accent rounded-md transition" title="New Chat" aria-label="New conversation"><Plus aria-hidden="true" className="w-4 h-4" /></button>
                <button onClick={closeMobileSheet} className="flex h-11 w-11 min-h-[44px] min-w-[44px] items-center justify-center text-muted-foreground hover:text-foreground hover:bg-accent rounded-md transition" title="Close" aria-label="Close conversations"><PanelRightClose aria-hidden="true" className="w-4 h-4" /></button>
              </div>
            </div>
            <div className="flex-1 overflow-y-auto p-2 space-y-1">
              {convsLoading && <p className="text-xs text-center text-muted-foreground py-4">Loading...</p>}
              {!convsLoading && scopedConversations.length === 0 && <p className="text-xs text-center text-muted-foreground py-4">{projectScope === ALL_PROJECTS ? "No conversations yet" : `No conversations in ${scopeLabel(projectScope, projectScopeOptions)}`}</p>}
              <DndContext sensors={dndSensors} collisionDetection={pointerWithin} onDragStart={handleDragStart} onDragOver={handleDragOver} onDragEnd={handleDragEnd} onDragCancel={handleDragCancel}>
                <SortableContext items={scopedConversations.map((c) => c.id)} strategy={verticalListSortingStrategy}>
                  {visibleCategories.map((category) => {
                    const folderConvIds = categorizedConversations.categorized.get(category.id) ?? [];
                    const isCollapsed = convPrefs.collapsed.has(category.id);
                    const isOver = overFolderId === category.id;
                    const isRenaming = renamingFolderId === category.id;
                    return (
                      <FolderItem key={category.id} id={category.id} name={category.name} isCollapsed={isCollapsed} isOver={isOver} isRenaming={isRenaming} renameValue={folderRenameValue} renameInputRef={folderRenameInputRef} onToggle={() => convPrefs.toggleCollapsed(category.id)} onStartRename={() => startRenameFolder(category.id, category.name)} onSaveRename={() => saveRenameFolder(category.id)} onCancelRename={cancelRenameFolder} onRenameChange={setFolderRenameValue} onDelete={() => convPrefs.deleteCategory(category.id)} convIds={folderConvIds} convById={convById} activeConvId={activeConvId} renamingConvId={renamingConvId} convRenameValue={renameValue} convRenameInputRef={renameInputRef} onSelectConv={(id) => { setMobileSheetOpen(false); setActiveConvId(id); }} onStartRenameConv={startRenameConv} onSaveRenameConv={saveRenameConv} onCancelRenameConv={cancelRenameConv} onRenameConvChange={setRenameValue} onDeleteConv={handleDeleteConv} onStopConv={handleStopConversation} activeDragId={activeDragId} renderMoveControl={renderMoveControl} runningIds={runningIds}  selectedConvIds={convSelected} toggleConvSelected={toggleConvSelected} />
                    );
                  })}
                  <UncategorizedDropZone id="__uncategorized__" convIds={categorizedConversations.uncategorized} convById={convById} activeConvId={activeConvId} renamingConvId={renamingConvId} renameValue={renameValue} renameInputRef={renameInputRef} onSelectConv={(id) => { setMobileSheetOpen(false); setActiveConvId(id); }} onStartRenameConv={startRenameConv} onSaveRenameConv={saveRenameConv} onCancelRenameConv={cancelRenameConv} onRenameConvChange={setRenameValue} onDeleteConv={handleDeleteConv} onStopConv={handleStopConversation} activeDragId={activeDragId} isOver={overFolderId === "__uncategorized__"} hasFolders={visibleCategories.length > 0} renderMoveControl={renderMoveControl} runningIds={runningIds}  selectedConvIds={convSelected} toggleConvSelected={toggleConvSelected} />
                </SortableContext>
                <DragOverlay dropAnimation={null}>
                  {activeDragId ? <div className="rounded-md bg-background border shadow-md px-3 py-2 text-sm text-foreground max-w-[200px] truncate">{conversationDisplayTitle({ title: convById.get(activeDragId)?.title })}</div> : null}
                </DragOverlay>
              </DndContext>
            </div>
            <div className="p-2 border-t border-black/10 dark:border-white/10 bg-black/[0.03] dark:bg-slate-900/30 shrink-0">
              <button onClick={() => { setMobileSheetOpen(false); handleNewChat(); }} className="w-full flex items-center justify-center space-x-2 py-3 px-3 rounded-xl bg-accent/50 hover:bg-accent text-muted-foreground hover:text-foreground text-xs font-medium transition border border-border/50 min-h-[44px]">
                <History aria-hidden="true" className="w-3.5 h-3.5 text-muted-foreground" />
                <span>View All History</span>
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Create Category Dialog */}
      <CreateCategoryDialog
        open={folderDialogOpen}
        onOpenChange={setFolderDialogOpen}
        onCreate={(name, description) => {
          convPrefs.createCategory(name, description);
          setFolderDialogOpen(false);
        }}
        existingNames={convPrefs.state.categories.map((c) => c.name)}
      />
    </div>
    </MarkdownProjectContext.Provider>
  );
}

// --- MessageBubble: renders a single persisted ChatMessage ----------

/**
 * askCardOf returns a row's clarifying card — the recorded ask_user call — when it should be drawn.
 *
 * IT EXISTS SO THE CARD CAN BE RENDERED SOMEWHERE OTHER THAN INSIDE THE ROW, and that separation is the
 * fix for "it's at the top of the text that was sent rather than at the bottom after the text".
 *
 * The card is the last thing inside MessageBubble, which is correct WHEN THE ROW IS THE WHOLE TURN. It is
 * wrong while a reply is still streaming: the row the card lives on sorts BEFORE the live text (it predates
 * it), so drawing the card inside that row puts it between the row's own prose and the live copy — the card
 * ends up stranded mid-reply, above text that arrived after the question was asked.
 *
 * So the caller lifts the card out of the row and emits it after the live text, which is where the operator
 * expects it (the newest thing, the thing being asked of them). The row keeps its prose and its reasoning.
 */
/**
 * SETTLED ASKS — the client's OWN memory of what it has answered.
 *
 * A card's settled state otherwise comes only from its transcript result, i.e. from a SERVER write. That
 * is what made an earlier attempt worse than the bug it fixed: when the write did not land — the ask fell
 * outside the lookup window, the turn failed, the request raced a refresh — the card stayed OPEN for ever
 * and the operator could not clear it.
 *
 * So the answer is also recorded HERE, in memory, the moment the operator gives it. The card clears
 * immediately and stays cleared for this session; the transcript remains the durable record and takes
 * over as soon as it catches up (a reload shows the answered card, because the server did record it).
 * Neither source can strand the operator: local state cannot be missing, and the server cannot be
 * outrun by a refresh.
 */
const settledAsks = new Map<string, string>();

/**
 * settledKey scopes a settle to its CONVERSATION.
 *
 * THE ID ALONE IS NOT AN IDENTITY, and treating it as one is what made a click silently do nothing:
 * "clicking an answer sometimes doesn't work unless I first refresh the page." The server minted tool-call ids
 * from a per-turn ledger, so the counter restarted every turn and every turn's ask was `tc-3`. This map is
 * module-level and never cleared, so answering an ask in one turn settled `tc-3` for the whole page lifetime —
 * and a LATER turn's `tc-3` was drawn `answered`, which disables every option button. A refresh re-initialises
 * the module and the card worked again, which is why it read as flakiness rather than a collision.
 *
 * The server now mints process-unique ids (internal/askorchicon/tool_ledger.go), which fixes the cause. This
 * scoping is the second lock on the same door: even if an id repeated, it could only ever affect the
 * conversation that produced it.
 */
/**
 * REPLY_DEADLINE_MS bounds a permission/question reply.
 *
 * The reply STARTS a conversation turn, so it is not instant — but it must not be unbounded either: the card's
 * buttons are disabled while it is in flight, and a reply that never settles leaves them disabled for the rest of
 * the page's life (see handleAskDecision). 30s is comfortably longer than a healthy acknowledgement and far
 * shorter than "until I refresh".
 */
const REPLY_DEADLINE_MS = 30_000;

/** withReplyDeadline rejects if p has not settled within REPLY_DEADLINE_MS. */
function withReplyDeadline<T>(p: Promise<T>): Promise<T> {
  return Promise.race([
    p,
    new Promise<T>((_, reject) =>
      setTimeout(() => reject(new Error("The platform did not acknowledge the answer in time.")), REPLY_DEADLINE_MS),
    ),
  ]);
}

function settledKey(convId: string, askId: string): string {
  return `${convId}\u0000${askId}`;
}

function markAskSettled(convId: string, askId: string, answer: string) {
  settledAsks.set(settledKey(convId, askId), answer);
}

function settledAnswerOf(convId: string, askId: string): string | undefined {
  return settledAsks.get(settledKey(convId, askId));
}

function askCardOf(convId: string, message: ChatMessage) {
  const asks = (message.toolCalls ?? []).filter((c) => isAskUserToolCall(c.functionName));
  if (asks.length === 0) return null;
  const resultOf = (id: string) =>
    (message.toolResults ?? []).find((r) => r.toolCallId === id);

  // ONE CARD PER MESSAGE, AND IT MUST BE THE OPEN ONE.
  //
  // REPORTED: "it never actually pops up for Claude adapter." claude's adapter announces an ask TWICE
  // (a tool_part and then its completion), so one turn can carry two ask calls — and this took the
  // FIRST, which was the phantom, recorded with an EMPTY result. "Has a result" then read as
  // "answered", with nothing as the answer, so the card was drawn as the settled line
  //
  //   Question "…" was dismissed — no answer sent
  //
  // from its very first frame — never a card at all. Measured on this deployment's own transcript row
  // for claude:
  //
  //   tc-3  ask_user  output ""                        ← used to be chosen
  //   tc-4  ask_user  output {"recorded":true,…}       ← the real one
  //
  // The card to draw is the call that is STILL AWAITING; a settled one is history and renders as its
  // own record. A locally settled id comes first so an answered card can never re-open on the wrong
  // call, and a parseable payload before a phantom, so a malformed duplicate cannot blank the question.
  const call = pickAskCall(
    asks,
    resultOf,
    (id) => settledAnswerOf(convId, id) !== undefined,
  );
  if (!call) return null;

  // LOCAL SETTLE WINS, so a card the operator has answered can never be re-drawn as pending.
  const local = settledAnswerOf(convId, call.id);
  if (local !== undefined) {
    return {
      id: call.id,
      question: parseAskUserArgs(call.arguments)?.question ?? "",
      options: parseAskUserArgs(call.arguments)?.options ?? [],
      allowOther: parseAskUserArgs(call.arguments)?.allowOther,
      answered: true,
      answer: local,
      error: undefined,
    };
  }
  const parsed = parseAskUserArgs(call.arguments);
  const result = resultOf(call.id);
  const said = (result?.output ?? "").trim();
  const plan = askCardPlan(true, !!parsed, !!result);
  if (!plan.render) return null;
  // A RESULT WHOSE OUTPUT IS THE AWAITING MARKER IS NOT AN ANSWER, and NEITHER IS AN EMPTY ONE.
  // askIsAnswered owns that rule, with the two shipped failures it exists to prevent.
  const answered = askIsAnswered(result);
  return {
    id: call.id,
    question: parsed?.question ?? "",
    options: parsed?.options ?? [],
    allowOther: parsed?.allowOther,
    answered,
    answer: answered ? said : "",
    error: plan.error,
  };
}

const MessageBubble = memo(function MessageBubble({
  convId,
  message,
  onMessageAction,
  actionsDisabledReason,
  onRetry,
  onSelectOption,
  highlight = "",
  cardLifted = false,
  proseLifted = false,
  at: atOverride,
}: {
  /**
   * convId scopes a recorded ask's settled state to this conversation. A card's "already answered" memory is
   * keyed by ask id, and an id is only an identity WITHIN the conversation that minted it — see settledKey.
   */
  convId: string;
  message: ChatMessage;
  /**
   * Per-message edit action handler and optional disabled reason; rendered as
   * `<MessageActions>` only for user messages so assistant rows don't allocate
   * a fresh element tree on every parent render.
   */
  onMessageAction?: (message: ChatMessage, action: MessageActionValue) => void;
  actionsDisabledReason?: string;
  onRetry?: () => void;
  // onSelectOption sends a clicked clarifying-question option as the answer to the
  // PAUSED turn (it goes over the reply RPC as the ask_user tool result).
  // onSelectOption answers a RECORDED clarifying question. It carries the ASK'S ID because the
  // answer is a REPLY to that ask, not an ordinary next message: only ReplyPermissionAsk replaces
  // the awaiting marker that IS the card's state. Sending the label as a message leaves the marker
  // in place, so the card stays open in every other client and comes back on the next reload —
  // which is what "I answer it and it asks again" was.
  onSelectOption?: (label: string, askId: string) => void;
  // highlight is the active in-transcript search query. It is threaded to the bubbles so a match is
  // marked WHERE IT IS: the filter already answers "which message", and on a long reply the operator
  // needs "which line". Empty (no search) renders exactly as before.
  highlight?: string;
  /**
   * cardLifted tells this bubble its clarifying card is being drawn ELSEWHERE (after the live text) and it
   * must not draw its own copy. See askCardOf: while a reply streams, the row the card lives on sorts before
   * the live text, so drawing the card inside the row strands it mid-reply.
   */
  cardLifted?: boolean;
  /**
   * at is this row's instant in epoch ms, when the CALLER already knows it.
   *
   * The transcript block carries it (built from the block's own `at`), and for an ANCHORED LIVE block that
   * value is the anchor row's clock — so a streaming reply shows the same time it will show once the turn
   * finalizes and the durable row replaces it. Deriving it from `message.createdAt` instead would leave a
   * live block with no time at all (the stream has no timestamp) and then make the time appear from nowhere
   * at the end of the turn.
   */
  at?: number;
  /**
   * proseLifted tells this bubble its TEXT and REASONING are being drawn by the live stream and it
   * must not draw its own copy.
   *
   * The in-flight row is kept in the transcript even while the reply streams, because it carries the
   * turn's tool calls and its recorded ask_user card — and the live stream carries neither. But it also
   * carried a 250ms-old snapshot of the very text the live stream is drawing, so the reply was painted
   * twice: once as the row's prose, once as the growing live copy. The operator: "while the model is
   * responding/thinking, it prints the message twice." See mirrorRowProseLifted.
   */
  proseLifted?: boolean;
}) {
  // WHICH SHELL DRAWS THIS MESSAGE. Decided in one tested place (lib/ask-bubble.ts)
  // rather than by a fall-through: `system` is the PLATFORM speaking about the
  // conversation — today a compaction record — and it used to land in the assistant's
  // bubble, claiming for the model the one event where attribution is the point.
  const kind = bubbleKindFor(message);

  if (kind === "user") {
    return (
      <UserBubble
        text={message.content}
        source="you"
        highlight={highlight}
        actions={
          onMessageAction ? (
            <MessageActions
              disabledReason={actionsDisabledReason}
              onAction={(action) => onMessageAction(message, action)}
            />
          ) : undefined
        }
        at={atOverride}
      />
    );
  }

  if (kind === "notice") {
    return <NoticeBubble text={message.content} />;
  }

  if (kind === "error") {
    const errModel = message.metadata?.modelRef;
    return (
      <div className="flex justify-start">
        <div className="max-w-[88%] rounded-2xl rounded-tl-sm border border-destructive/50 bg-destructive/10 px-4 py-3">
          {/* THE PARTIAL REPLY COMES FIRST, WHEN THERE IS ONE.
              A turn that streamed text and THEN failed still has that text persisted — the server
              keeps it under the turn's own row. Rendering only the error discarded it, so a long
              reply that died at the end read as an empty turn. The same mistake, in its worst form,
              deleted a whole stopped turn from the screen. Content is the turn's output; the error
              is a note about how it ended, not a replacement for what it produced. */}
          {message.content ? (
            <div className="mb-2">
              <AssistantBubble
                text={message.content}
                label="Orchicon"
                highlight={highlight}
                at={atOverride}
                attachments={message.attachments}
              />
            </div>
          ) : null}
          <p className="text-sm text-destructive mb-1">
            {message.metadata?.error}
          </p>
          {/* The model the failed turn dispatched on — a stalled Ask Orchicon
              turn is almost always a model/provider problem (rate limit,
              quota, unavailable model), and naming it turns a mystery into a
              fixable config check. */}
          {errModel && (
            <p className="text-xs text-muted-foreground mt-1 [overflow-wrap:anywhere]">
              Model: <span className="font-mono">{errModel}</span> — if this
              repeats, check Settings → Default models.
            </p>
          )}
          {onRetry && (
            <Button variant="outline" size="sm" onClick={onRetry} className="mt-2">
              <RefreshCw aria-hidden="true" className="h-3.5 w-3.5 mr-1" />
              Retry
            </Button>
          )}
        </div>
      </div>
    );
  }

  // Assistant message — check for reasoning in metadata
  const reasoning = ("reasoning" in message ? (message as { reasoning?: string[] }).reasoning : undefined) as string[] | undefined;
  const hasReasoning = Array.isArray(reasoning) && reasoning.length > 0;

  // THE TURN'S RECORDED TOOL CALLS, AS ROWS.
  //
  // They were DROPPED here, so a tool row existed only while the SSE stream was live: the moment a turn
  // finalized and the page was re-read, every call it had made vanished from the transcript. On an
  // antigravity turn those rows ARE the record of the work (agy reports `run_command`, `view_file`,
  // `read_url_content` as tool calls), so a reloaded agy conversation showed a reply with no evidence
  // behind it. See lib/ask-tool-rows.ts and its Go mirror internal/tui/chat/toolrows.go.
  const toolRows = durableToolRows(message);

  // THE CARD COMES FROM ONE PLACE. `askCardOf` owns every rule — which of the message's ask calls
  // to draw (claude announces one twice, and the FIRST is a phantom with an empty result), whether
  // it is answered (a result is not an answer: an empty one and the awaiting marker are both "still
  // open"), and whether to draw at all. This block used to re-derive all of it inline, and the copy
  // had already drifted: it took the first ask call and treated any result as an answer, which is
  // exactly the pair of defects that made the card settle itself on arrival or never appear.
  const askCard = askCardOf(convId, message);

  return (
    <>
      {hasReasoning && !proseLifted && (
        <ReasoningBubble text={reasoning!.join("\n")} />
      )}
      {/* A running turn's mirrored partial row can hold reasoning but no text
          yet (the model is still thinking) — skip the empty bubble shell. */}
      {/* THE TURN'S TOOL CALLS, in ledger order, BEFORE the reply.
          They were drawn AFTER the prose, which inverts the turn: the shape is reason -> act -> reply,
          and acts below the reply read as something that happened afterwards. The operator: "All of
          your last bash calls are listed below your response to me. I would think they should be above
          that and your final message is what should be at the bottom." The CARD still comes last. */}
      {toolRows.length > 0 && (
        <div className="mt-1 space-y-1" data-testid="ask-tool-rows">
          {toolRows.map((row, i) => (
            <ToolCard key={toolRowKey(row, i)} tool={row} />
          ))}
        </div>
      )}
      {message.content && !proseLifted && (
        // THE ROW'S OWN TIME. AssistantBubble has always been able to draw `at` (AssistantBubble.tsx) and
        // this call never passed it, so the model's replies were the only blocks in the transcript with no
        // time on them. `createdAt` is the SERVER's instant for the row, so a reloaded transcript and a live
        // one agree; a row with none omits it rather than claiming epoch 0.
        //
        // THE ROW'S ATTACHMENTS come with the reply they belong to. Today `attachments` is always
        // empty — Feature 1 (the media endpoints that fill `ChatMessage.attachments`) is not on this
        // branch — so passing it is inert rather than broken, and the tiles appear the moment the
        // server populates the field.
        <AssistantBubble
          text={message.content}
          label="Orchicon"
          highlight={highlight}
          at={atOverride}
          attachments={message.attachments}
        />
      )}
      {/* A STOPPED TURN SAYS SO, beside the reply it kept. The text above is the turn's real output up
          to the stop; this is the note about how it ended. Kept as prose rather than the error shell
          because nothing failed — the operator chose it. */}
      {message.metadata?.stopped && (
        <p className="mt-1 text-xs text-muted-foreground italic">{message.metadata.stopped}</p>
      )}
      {/* THE QUESTION CARD IS THE LAST THING IN THE MESSAGE.

          It is the thing the operator ACTS ON, not a transcript note buried
          above the prose that followed the call. The tool call is chronologically
          first, but reading order is not chronology — the operator: "it is ON TOP
          of a bunch of other text you sent. That is not intuitive. It should be at
          the bottom (newest/recent)." The TUI emits its card last for the same
          reason (chat.conversationItems), so the two clients read the same way. */}
      {askCard && !cardLifted && (
        <AskCard
          question={askCard.question}
          options={askCard.options}
          allowOther={askCard.allowOther}
          answered={askCard.answered}
          answer={askCard.answer}
          error={askCard.error}
          onSelect={(label) => onSelectOption?.(label, askCard.id)}
        />
      )}
    </>
  );
});

// parseComposerCommand lives in @/lib/composer-command (a pure, unit-tested
// module) because the grammar must stay identical to the TUI's ParseSlash — see
// internal/tui/slash.go. It is imported at the top of this file.

// --- ChatInputField: auto-resizing textarea with attach/voice/send ---

// THE MESSAGE BOUND THE SERVER ENFORCES, mirrored here so the composer can warn BEFORE a send is refused.
// The authority is internal/chatlimits (Go); these two numbers must move together, which is why they are
// named once, here, rather than inlined at the render.
const MAX_MESSAGE_CHARS = 100_000;
const CHAR_WARN_AT = Math.floor(MAX_MESSAGE_CHARS * 0.8);

function ChatInputField({
  onSend,
  onStop,
  isStreaming,
  // Null when nothing is awaiting a turn-start ack, or when no conversation id
  // is known — `shouldSendLockGuard` keeps the ack guard on in that case, since
  // a null id is treated as an unacked stream.
  pendingReplyId = null,
  placeholder = "Ask Orchicon anything...",
  mode = ConversationMode.BRAINSTORM,
  onModeChange,
  projectOptions,
  projectId = "",
  onProjectChange,
  fullsend = false,
  onFullsendChange,
  convId,
  modelRef = "",
  onModelChange,
  restoreDraft,
  onCompact,
  compacting = false,
  textareaRef,
}: {
  onSend: (text: string, attachments?: AttachmentInput[]) => Promise<boolean>;
  onStop: () => void;
  isStreaming: boolean;
  // pendingReplyId is this conversation's acked reply id (streams[convId].pendingReplyId),
  // supplied so the send-lock can distinguish "a turn the server owns" from "a double-click
  // before the ack" — the guard that used to wedge the composer (see lib/ask-composer-send).
  pendingReplyId?: string | null;
  placeholder?: string;
  mode?: ConversationMode;
  onModeChange?: (mode: ConversationMode) => void;
  // THE PROJECT CONTROL on the composer row, alongside the mode. It is supplied whenever there is a
  // list of projects to choose from, which includes the HERO (no conversation yet) — that is the
  // whole point, because choosing the workspace at creation is what was missing. OnChange holds the
  // choice before a conversation exists and applies it immediately once one does.
  projectOptions?: ScopeOption[];
  projectId?: string;
  onProjectChange?: (projectId: string) => void;
  // fullsend is the conversation's FULLSEND state AS THE SERVER REPORTS IT, and
  // onFullsendChange writes it. Both are SUPPLIED ONLY WHEN A CONVERSATION IS OPEN: there is no
  // pending form (see handleFullsendChange), so the control is absent on the hero rather than
  // present and inert.
  fullsend?: boolean;
  onFullsendChange?: (on: boolean) => void;
  convId?: string | null;
  // modelRef is the model answering this conversation. The session stat strip
  // reports it alongside the context / tokens / cache / cost numbers.
  modelRef?: string;
  // onModelChange retargets the model. The PARENT decides the meaning: with a
  // conversation open it writes that conversation, and on the hero (no
  // conversation yet) it holds the choice for the create.
  onModelChange?: (ref: string) => void;
  // When the parent detects a reply failure (a turn that was acked but whose
  // reply errored), it signals this with the sent text so the composer puts
  // it back in the box. Null/absent = nothing to restore.
  restoreDraft?: { convId: string; text: string; token: number } | null;
  // onCompact runs the /compact command (free context by compacting this
  // conversation's history). It resolves to the OUTCOME: `compacted`
  // distinguishes a real compaction from a server-side DECLINE (whose reason
  // arrives in `detail`), so a decline is not dressed up as a success.
  onCompact?: (convId: string) => Promise<{ detail: string; compacted: boolean }>;
  // compacting reports that a compaction is IN FLIGHT, so the control can show
  // progress during the wait instead of sitting mute and greyed. The parent
  // derives it from the mutation's OWN lifecycle (isPending), which settles
  // with the request, rather than a flag this component must remember to clear.
  compacting?: boolean;
  // textareaRef exposes the composer's textarea to the page, so the transcript
  // search's Escape can return focus here. Optional: the hero composer passes none.
  textareaRef?: MutableRefObject<HTMLTextAreaElement | null>;
}) {
  // The input stays ENABLED while streaming: sending mid-reply is the
  // interject path (interrupt + redirect), not a rejected "already
  // processing" send. Only the Stop button is offered alongside Send.
  const [text, setText] = useState("");
  const [attachments, setAttachments] = useState<AttachmentInput[]>([]);
  const [sending, setSending] = useState(false);
  const inputRef = useRef<HTMLTextAreaElement | null>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  // The session stat strip (ask model · context · tokens · cache · cost). It
  // re-reads when a turn COMPLETES — a finished turn is exactly when new usage
  // lands — and when the conversation changes.
  const { line: metricsLine, stats: statsLine } = useAskMetricsLive(convId, modelRef, isStreaming);

  // The speed figures for THIS conversation's model on ITS adapter. Same scope (session) and same
  // refresh trigger (turn completion, conversation switch) as the strip above, so the two rows can
  // never disagree about which conversation they are describing.
  const speed = useAskSpeedLive(convId, modelRef, isStreaming);

  // On a reply failure the parent signals the text to put back in the box.
  // No sessionStorage draft persistence — the box is cleared on send and the
  // text is only restored when a send actually fails, so it never lingers
  // across conversations or while a reply is in flight.
  useEffect(() => {
    if (restoreDraft && restoreDraft.convId === convId && restoreDraft.text) {
      setText(restoreDraft.text);
    }
  }, [restoreDraft, convId]);

  const handleTextChange = useCallback(
    (e: React.ChangeEvent<HTMLTextAreaElement>) => {
      setText(e.target.value);
      e.target.style.height = "auto";
      e.target.style.height = `${Math.min(e.target.scrollHeight, 192)}px`;
    },
    [],
  );

  // --- attachment constants (server is authoritative: 5 / 10MB / 20MB) ---
  const MAX_ATTACHMENTS = 5;
  const MAX_FILE_BYTES = 10 * 1024 * 1024;
  const MAX_TOTAL_BYTES = 20 * 1024 * 1024;
  const ACCEPTED_EXTS = new Set([
    "png","jpg","jpeg","gif","webp","svg","bmp","pdf","txt","md","mdx","json","csv","yaml","yml","html","css","js","ts","tsx","go","py","rs","java","sh","xml","log",
  ]);
  const getExt = (name: string) => name.split(".").pop()?.toLowerCase() ?? "";
  const isAllowedFile = (file: File): boolean => {
    const mime = (file.type || "").toLowerCase();
    const ext = getExt(file.name);
    if (mime.startsWith("image/")) return true;
    if (mime.startsWith("text/")) return true;
    if (mime.includes("json") || mime.includes("csv") || mime.includes("pdf") || mime.includes("xml") || mime.includes("yaml")) return true;
    if (ext && ACCEPTED_EXTS.has(ext)) return true;
    // empty mime but known extension — allow
    if (!mime && ext && ACCEPTED_EXTS.has(ext)) return true;
    return false;
  };

  const [pendingReads, setPendingReads] = useState(0);

  // When the running compaction started (ms since epoch). The RPC is UNARY and
  // server-side it runs a summarize MODEL CALL, so it can take tens of seconds
  // and reports no intermediate progress at all. The control therefore shows an
  // ELAPSED timer, not a percentage: elapsed time is the one progress fact the
  // client actually has, and a fabricated progress bar would imply a
  // measurement the server never sends.
  const [compactStartedAt, setCompactStartedAt] = useState<number | null>(null);

  // runCompact frees this conversation's context (the /compact action). ONE
  // implementation, shared by the typed command and the toolbar button, so the
  // two can never drift on the guards — the same reason the TUI keeps a single
  // command path.
  //
  // It deliberately does NOT touch the composer text: the typed path clears the
  // box itself (the command text was consumed), while the button must never wipe
  // a draft the operator is in the middle of writing.
  const runCompact = useCallback(async () => {
    if (!convId) {
      useToastStore.getState().push({ kind: "error", message: "No conversation open — send a message first." });
      return;
    }
    // Refuse mid-turn: compaction rewrites the history the running turn is
    // generating from, so doing it underneath a live answer would corrupt it.
    // (The TUI refuses identically — CanCompact.)
    if (isStreaming) {
      useToastStore.getState().push({
        kind: "error",
        message: "A turn is in flight — stop it before /compact (compaction rewrites the history the turn is using).",
      });
      return;
    }
    if (!onCompact) return;
    setSending(true);
    setCompactStartedAt(Date.now());
    try {
      const res = await onCompact(convId);
      // A DECLINE is not an achievement: the server reports compacted=false with
      // its reason ("only N messages so far"), and rendering that as a green
      // success toast reads as if something happened when nothing did.
      useToastStore.getState().push({
        kind: res.compacted ? "success" : "info",
        message: res.detail || (res.compacted ? "conversation compacted" : "nothing to compact"),
      });
    } catch (err) {
      useToastStore.getState().push({
        kind: "error",
        message: `/compact failed: ${err instanceof Error ? err.message : String(err)}`,
      });
    } finally {
      setSending(false);
      setCompactStartedAt(null);
    }
  }, [convId, isStreaming, onCompact]);

  // Why compaction is unavailable right now ("" = available). Surfacing the
  // reason on the control BEFORE the click beats a toast AFTER it — these are
  // the same two conditions runCompact refuses on.
  // A RUNNING compaction is deliberately NOT one of the refusal reasons. It used
  // to report "Working…" here, which rendered as a dead greyed button: nothing
  // moved, so the operator could not tell work from a hang until the completion
  // toast appeared. While compacting, the control reports its own progress (see
  // the button) instead of a refusal — the disabled state stays (a second fire
  // would race the rewrite), but it is no longer mute.
  const compactBlocked = !convId
    ? "Open a conversation first"
    : isStreaming
      ? "A turn is in flight — stop it before compacting"
      : !compacting && sending
        ? "Working…"
        : "";

  // Disabled while compacting as well as when refused, so the in-flight state
  // cannot double-fire — but it is the PROGRESS rendering that fills the wait.
  const compactDisabled = compacting || compactBlocked !== "";

  // Whether this conversation's stream slot is OWNED by an in-flight turn: a
  // reply is streaming, or the server has acked one (pendingReplyId) and the
  // turn may still be running. Anything else means the previous `sending`
  // belongs to a stream that is no longer this slot's business.
  const slotOwned = isStreaming || pendingReplyId !== null;

  const handleSubmit = useCallback(async () => {
    // The sending lock only guards a double-click on a FRESH send. While a
    // turn is streaming, `sending` stays true for the whole turn (onSend
    // resolves only when the stream ends), so locking unconditionally would
    // swallow every interject attempt mid-reply — the box already cleared on
    // submit, so a submit during a stream IS a deliberate interject
    // (interrupt + redirect), not an accidental duplicate.
    // THE LOCK GUARDS ONLY THE PRE-ACK WINDOW (see lib/ask-composer-send).
    // While a turn is streaming, a submit is a deliberate interject. Once the
    // turn is acked (pendingReplyId), the server owns it. Only a second
    // submit while the first still awaits its ack is a double-click to swallow.
    // This keeps `sending` from wedging the composer across the whole stream
    // lifetime — a stop, a conversation switch, or a stream ending before the
    // `for await` unwound no longer blocks Send/Enter until a page refresh.
    //
    // THE LOCK IS ALSO RELEASED WHEN THE STREAM SLOT STOPS OWNING IT. `sending`
    // is component-global and `onSend` resolves only when the stream ends, so a
    // switch to an idle conversation (or a stop) would otherwise leave a stale
    // lock behind and swallow the next Send. The slot is the authority: while it
    // is idle, a submit is a FRESH send for whatever conversation is active.
    if (shouldSendLockGuard(sending, isStreaming, pendingReplyId, slotOwned)) return;
    if (pendingReads > 0) {
      useToastStore.getState().push({ kind: "info", message: `Still loading ${pendingReads} file(s)...` });
      return;
    }
    const sentText = text.trim();
    const sentAttachments = attachments.length > 0 ? attachments : undefined;

    // Composer commands are intercepted BEFORE the send path, so a command is
    // never delivered to the model as a chat message. Only /compact exists
    // today; an unknown /word intentionally falls through to chat (the server
    // is the authority on what a message is, and silently swallowing an
    // unrecognized slash would lose the user's text).
    const cmd = parseComposerCommand(sentText);
    if (cmd && cmd.name === COMPACT_COMMAND) {
      setText("");
      if (inputRef.current) inputRef.current.style.height = "auto";
      await runCompact();
      return;
    }

    if (sentText || attachments.length > 0) {
      setSending(true);
      // Clear the box immediately on send (no lingering text while the model
      // responds); the sent text is captured for recovery on failure.
      setText("");
      setAttachments([]);
      if (inputRef.current) {
        inputRef.current.style.height = "auto";
      }
      try {
        const ok = await onSend(sentText, sentAttachments);
        if (!ok) {
          // Pre-ack failure: put the text back so the user can fix & retry.
          setText(sentText);
          setAttachments(sentAttachments ?? []);
        }
      } finally {
        setSending(false);
      }
    }
  }, [sending, text, attachments, onSend, pendingReads, isStreaming, pendingReplyId, slotOwned, convId, onCompact, runCompact]);

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent) => {
      if (e.key === "Enter" && !e.shiftKey) {
        e.preventDefault();
        handleSubmit();
      }
    },
    [handleSubmit],
  );

  const handleFileSelect = useCallback(
    (e: React.ChangeEvent<HTMLInputElement>) => {
      const files = e.target.files;
      if (!files || files.length === 0) return;
      const existingTotal = attachments.reduce((s, a) => s + (a.data?.length ?? 0), 0);
      let queuedCount = 0;
      let queuedBytes = 0;
      for (const file of Array.from(files)) {
        if (attachments.length + queuedCount >= MAX_ATTACHMENTS) {
          useToastStore.getState().push({ kind: "error", message: `Too many attachments (max ${MAX_ATTACHMENTS})` });
          break;
        }
        if (!isAllowedFile(file)) {
          useToastStore.getState().push({ kind: "error", message: `Unsupported file type: ${file.name}` });
          continue;
        }
        if (file.size > MAX_FILE_BYTES) {
          useToastStore.getState().push({ kind: "error", message: `File too large (max 10MB): ${file.name}` });
          continue;
        }
        if (existingTotal + queuedBytes + file.size > MAX_TOTAL_BYTES) {
          useToastStore.getState().push({ kind: "error", message: `Attachments too large (max 20MB total)` });
          continue;
        }
        queuedCount++;
        queuedBytes += file.size;
        setPendingReads((n) => n + 1);
        const reader = new FileReader();
        reader.onload = () => {
          const input = new AttachmentInput();
          input.name = file.name;
          // infer mime when empty via extension
          let mime = file.type;
          if (!mime) {
            const ext = getExt(file.name);
            if (ext === "json") mime = "application/json";
            else if (ext === "csv") mime = "text/csv";
            else if (ext === "pdf") mime = "application/pdf";
            else if (ext === "md" || ext === "mdx") mime = "text/markdown";
            else if (ext === "txt") mime = "text/plain";
            else mime = "application/octet-stream";
          }
          input.mimeType = mime;
          input.data = new Uint8Array(reader.result as ArrayBuffer);
          setAttachments((prev) => (prev.length >= MAX_ATTACHMENTS ? prev : [...prev, input]));
          setPendingReads((n) => Math.max(0, n - 1));
        };
        reader.onerror = () => {
          useToastStore.getState().push({ kind: "error", message: `Failed to read ${file.name}` });
          setPendingReads((n) => Math.max(0, n - 1));
        };
        reader.readAsArrayBuffer(file);
      }
      e.target.value = "";
    },
    [attachments],
  );

  const handlePaste = useCallback(
    (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
      const items = e.clipboardData?.items;
      if (!items) return;
      const imageFiles: File[] = [];
      for (let i = 0; i < items.length; i++) {
        const item = items[i];
        if (item.kind === "file" && item.type.startsWith("image/")) {
          const file = item.getAsFile();
          if (file) imageFiles.push(file);
        }
      }
      if (imageFiles.length === 0) return;
      e.preventDefault();
      const existingTotal = attachments.reduce((s, a) => s + (a.data?.length ?? 0), 0);
      let queuedCount = 0;
      let queuedBytes = 0;
      for (const file of imageFiles) {
        if (attachments.length + queuedCount >= MAX_ATTACHMENTS) {
          useToastStore.getState().push({ kind: "error", message: `Too many attachments (max ${MAX_ATTACHMENTS})` });
          break;
        }
        if (file.size > MAX_FILE_BYTES) {
          useToastStore.getState().push({ kind: "error", message: `Image too large (max 10MB): ${file.name || "pasted image"}` });
          continue;
        }
        if (existingTotal + queuedBytes + file.size > MAX_TOTAL_BYTES) {
          useToastStore.getState().push({ kind: "error", message: `Attachments too large (max 20MB total)` });
          continue;
        }
        queuedCount++;
        queuedBytes += file.size;
        setPendingReads((n) => n + 1);
        const reader = new FileReader();
        reader.onload = () => {
          const input = new AttachmentInput();
          input.name = file.name || `pasted-image-${Date.now()}.png`;
          input.mimeType = file.type || "image/png";
          input.data = new Uint8Array(reader.result as ArrayBuffer);
          setAttachments((prev) => (prev.length >= MAX_ATTACHMENTS ? prev : [...prev, input]));
          setPendingReads((n) => Math.max(0, n - 1));
        };
        reader.onerror = () => {
          useToastStore.getState().push({ kind: "error", message: `Failed to read ${file.name || "pasted image"}` });
          setPendingReads((n) => Math.max(0, n - 1));
        };
        reader.readAsArrayBuffer(file);
      }
    },
    [attachments],
  );

  const [dragOver, setDragOver] = useState(false);
  const handleDragOver = useCallback((e: React.DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    setDragOver(true);
  }, []);
  const handleDragLeave = useCallback((e: React.DragEvent) => {
    e.preventDefault();
    e.stopPropagation();
    setDragOver(false);
  }, []);
  const handleDrop = useCallback(
    (e: React.DragEvent) => {
      e.preventDefault();
      e.stopPropagation();
      setDragOver(false);
      const files = e.dataTransfer?.files;
      if (!files) return;
      const existingTotal = attachments.reduce((s, a) => s + (a.data?.length ?? 0), 0);
      let queuedCount = 0;
      let queuedBytes = 0;
      for (const file of Array.from(files)) {
        if (attachments.length + queuedCount >= MAX_ATTACHMENTS) {
          useToastStore.getState().push({ kind: "error", message: `Too many attachments (max ${MAX_ATTACHMENTS})` });
          break;
        }
        if (!isAllowedFile(file)) {
          useToastStore.getState().push({ kind: "error", message: `Unsupported file type: ${file.name}` });
          continue;
        }
        if (file.size > MAX_FILE_BYTES) {
          useToastStore.getState().push({ kind: "error", message: `File too large (max 10MB): ${file.name}` });
          continue;
        }
        if (existingTotal + queuedBytes + file.size > MAX_TOTAL_BYTES) {
          useToastStore.getState().push({ kind: "error", message: `Attachments too large (max 20MB total)` });
          continue;
        }
        queuedCount++;
        queuedBytes += file.size;
        setPendingReads((n) => n + 1);
        const reader = new FileReader();
        reader.onload = () => {
          const input = new AttachmentInput();
          input.name = file.name;
          let mime = file.type;
          if (!mime) {
            const ext = getExt(file.name);
            if (ext === "json") mime = "application/json";
            else if (ext === "csv") mime = "text/csv";
            else if (ext === "pdf") mime = "application/pdf";
            else if (ext === "md" || ext === "mdx") mime = "text/markdown";
            else if (ext === "txt") mime = "text/plain";
            else mime = "application/octet-stream";
          }
          input.mimeType = mime;
          input.data = new Uint8Array(reader.result as ArrayBuffer);
          setAttachments((prev) => (prev.length >= MAX_ATTACHMENTS ? prev : [...prev, input]));
          setPendingReads((n) => Math.max(0, n - 1));
        };
        reader.onerror = () => {
          useToastStore.getState().push({ kind: "error", message: `Failed to read ${file.name}` });
          setPendingReads((n) => Math.max(0, n - 1));
        };
        reader.readAsArrayBuffer(file);
      }
    },
    [attachments],
  );

  const [isRecording, setIsRecording] = useState(false);
  const mediaRecorderRef = useRef<MediaRecorder | null>(null);
  const audioChunksRef = useRef<Blob[]>([]);

  const handleVoiceInput = useCallback(async () => {
    const pushToast = useToastStore.getState().push;

    if (
      "webkitSpeechRecognition" in window ||
      "SpeechRecognition" in window
    ) {
      const SpeechRecognitionCtor =
        window.SpeechRecognition ?? window.webkitSpeechRecognition;
      if (!SpeechRecognitionCtor) return;
      const recognition = new SpeechRecognitionCtor();
      recognition.lang = "en-US";
      recognition.interimResults = false;
      recognition.onresult = (event: SpeechRecognitionEvent) => {
        const transcript = event.results[0][0].transcript;
        setText((prev) => (prev ? prev + " " : "") + transcript);
      };
      recognition.onerror = () => {
        pushToast({
          kind: "error",
          message:
            "Voice input failed. Check your microphone permissions.",
        });
      };
      recognition.start();
      return;
    }

    if (!navigator.mediaDevices?.getUserMedia) {
      pushToast({
        kind: "info",
        message:
          "Voice input requires a browser with SpeechRecognition (Chrome/Edge) or media recording support.",
      });
      return;
    }

    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: true,
      });
      const recorder = new MediaRecorder(stream);
      mediaRecorderRef.current = recorder;
      audioChunksRef.current = [];
      setIsRecording(true);

      recorder.ondataavailable = (e) => {
        if (e.data.size > 0) audioChunksRef.current.push(e.data);
      };

      recorder.onstop = () => {
        setIsRecording(false);
        stream.getTracks().forEach((t) => t.stop());
        const blob = new Blob(audioChunksRef.current, {
          type: "audio/webm",
        });
        if (blob.size > MAX_FILE_BYTES) {
          pushToast({ kind: "error", message: `Audio too large (max 10MB)` });
          return;
        }
        const existingTotal = attachments.reduce((s, a) => s + (a.data?.length ?? 0), 0);
        if (existingTotal + blob.size > MAX_TOTAL_BYTES) {
          pushToast({ kind: "error", message: `Attachments too large (max 20MB total)` });
          return;
        }
        if (attachments.length >= MAX_ATTACHMENTS) {
          pushToast({ kind: "error", message: `Too many attachments (max ${MAX_ATTACHMENTS})` });
          return;
        }
        setPendingReads((n) => n + 1);
        const reader = new FileReader();
        reader.onload = () => {
          const input = new AttachmentInput();
          input.name = "voice_input.webm";
          input.mimeType = "audio/webm";
          input.data = new Uint8Array(reader.result as ArrayBuffer);
          setAttachments((prev) => (prev.length >= MAX_ATTACHMENTS ? prev : [...prev, input]));
          setPendingReads((n) => Math.max(0, n - 1));
          pushToast({
            kind: "success",
            message:
              "Audio recorded and attached. Send your message to have Orchicon process it.",
          });
        };
        reader.onerror = () => {
          pushToast({ kind: "error", message: "Failed to read audio" });
          setPendingReads((n) => Math.max(0, n - 1));
        };
        reader.readAsArrayBuffer(blob);
      };

      recorder.onerror = () => {
        setIsRecording(false);
        stream.getTracks().forEach((t) => t.stop());
        pushToast({ kind: "error", message: "Recording failed." });
      };

      recorder.start();
      setTimeout(() => {
        if (recorder.state === "recording") recorder.stop();
      }, 10000);
    } catch {
      pushToast({
        kind: "error",
        message: "Microphone access denied or unavailable.",
      });
    }
  }, [attachments]);

  const handleStopRecording = useCallback(() => {
    if (mediaRecorderRef.current?.state === "recording") {
      mediaRecorderRef.current.stop();
    }
  }, []);

  return (
    <div className="p-4">
      {pendingReads > 0 && (
        <div className="mb-2 text-xs text-muted-foreground animate-pulse" aria-live="polite">
          Loading {pendingReads} file(s)...
        </div>
      )}
      {attachments.length > 0 && (
        <div className="mb-2 flex flex-wrap gap-2">
          {attachments.map((a, i) => {
            const isImage = a.mimeType?.startsWith("image/");
            let previewUrl: string | undefined;
            try {
              if (isImage && a.data && a.data.length > 0) {
                // Use data URL (no object URL leak) — small preview, auto-revoked on remove
                let binary = "";
                const bytes = a.data as unknown as Uint8Array;
                for (let k = 0; k < bytes.length; k++) binary += String.fromCharCode(bytes[k]);
                // chunk to avoid stack overflow on large images
                previewUrl = `data:${a.mimeType};base64,${btoa(binary)}`;
              }
            } catch { /* inline base64 decode is best-effort — fall through to no-preview */ }
            return (
              <span
                key={i}
                className="inline-flex items-center gap-1 rounded-md bg-muted px-2 py-1 text-xs"
              >
                {isImage && previewUrl ? (
                  <img src={previewUrl} alt={a.name} className="h-8 w-8 rounded object-cover" />
                ) : (
                  <Paperclip aria-hidden="true" className="h-3 w-3" />
                )}
                <span className="max-w-[120px] truncate">{a.name}</span>
                <span className="text-muted-foreground">{a.data ? `${(a.data.length / 1024).toFixed(1)}KB` : ""}</span>
                <button
                  onClick={() =>
                    setAttachments((prev) => prev.filter((_, j) => j !== i))
                  }
                  className="ml-1 text-muted-foreground hover:text-foreground"
                >
                  ×
                </button>
              </span>
            );
          })}
        </div>
      )}
      {/* NO `overflow-hidden` ON THIS BOX, and the removal is the fix rather than a tidy-up.
          It clipped the composer row's popovers: the project pill's menu opens BELOW the row, and with the
          box clipping at its own rounded edge the menu was cut off mid-item — "the project dropdown is being
          swallowed by the bubble. It needs to be on top." The same box wraps the MODE control, which grows the
          same kind of popover, so both were being clipped by one rule.
          The radii that `overflow-hidden` was really there for (the glass panel's inner content meeting its
          rounded border) are preserved by the `rounded-2xl` on the glass surface itself; nothing inside this
          box paints past the corners, so removing the clip costs no visual containment and restores the
          popovers. */}
      <div
        className={`glass-input rounded-2xl p-2.5 ${dragOver ? "ring-2 ring-cyan-400 border-dashed" : ""}`}
        onDragOver={handleDragOver}
        onDragLeave={handleDragLeave}
        onDrop={handleDrop}
      >
        {/* Textarea area */}
        <div className="flex items-end gap-2 px-1 pb-1">
          <Sparkles aria-hidden="true" className="h-4 w-4 text-cyan-700 dark:text-cyan-400 shrink-0 mb-1.5" />
          <button
            type="button"
            onClick={() => fileInputRef.current?.click()}
            className="shrink-0 rounded-md border border-black/10 dark:border-white/10 bg-black/[0.04] dark:bg-white/5 p-1.5 text-muted-foreground hover:text-cyan-700 dark:hover:text-cyan-300 hover:bg-black/5 dark:hover:bg-white/10 transition-colors"
            title="Attach file"
            aria-label="Attach file"
          >
            <Paperclip aria-hidden="true" className="h-4 w-4" />
          </button>
          <textarea
            ref={(el) => {
              inputRef.current = el;
              if (textareaRef) textareaRef.current = el;
            }}
            value={text}
            onChange={handleTextChange}
            onKeyDown={handleKeyDown}
            onPaste={handlePaste}
            placeholder={placeholder}
            rows={1}
            className="flex-1 resize-none bg-transparent px-1 py-0 text-sm leading-6 outline-none placeholder:text-muted-foreground min-h-[24px] max-h-[192px]"
          />
          <button
            onClick={isRecording ? handleStopRecording : handleVoiceInput}
            className={cn(
              "shrink-0 rounded p-1",
              isRecording
                ? "text-destructive hover:bg-destructive/10 animate-pulse"
                : "text-muted-foreground hover:text-foreground hover:bg-accent",
            )}
            title={isRecording ? "Stop recording" : "Voice input"}
          >
            <Mic aria-hidden="true" className="h-4 w-4" />
          </button>
        </div>
        {/* RECENT SPEED (child 2 of speed telemetry) — and its PLACEMENT is the fix, not the styling.
            The figures sit ABOVE the toolbar, inside this box, which deliberately has no overflow
            clip (see the note above): the row wraps to a second line as the viewport narrows and the
            box grows downward, so Send and the mode dropdown keep their row at every width. Putting
            them IN the toolbar would make them compete with the controls for one line, and the only
            ways to win that competition are the two the composer used to rely on — truncate (hides
            the sample count, which is the segment that says whether the figure means anything) or
            `hidden sm:inline` (hides the whole figure). A hidden figure is a missing figure.
            Gated on convId because there is no conversation on the hero: no session, no recorded
            turns, so nothing to average — and a `speed —` there would be a claim about a
            conversation that does not exist. */}
        {convId && (
          <AskSpeedStats
            summary={speed.summary}
            loading={speed.isLoading}
            error={speed.isError}
          />
        )}
        {/* Bottom toolbar — send/stop on left, mode dropdown on the right */}
        <div className="flex items-center justify-between gap-2 border-t border-border/40 px-3 py-2.5">
          {/* shrink-0 on the actions: Send is the one control that must never be squeezed onto a
              second row when the row beside it wraps. */}
          <div className="flex shrink-0 items-center gap-1.5">
            {isStreaming ? (
              <>
                <Button
                  onClick={handleSubmit}
                  disabled={pendingReads > 0 || (!text.trim() && attachments.length === 0)}
                  size="sm"
                  className="bg-gradient-to-r from-cyan-500 to-blue-600 hover:from-cyan-600 hover:to-blue-700 text-white border-0 disabled:opacity-50"
                  title={pendingReads > 0 ? `Loading ${pendingReads} file(s)...` : "Send interrupts the current reply and redirects the model"}
                >
                  Send
                </Button>
                <Button onClick={onStop} variant="destructive" size="sm">
                  <Square aria-hidden="true" className="h-3.5 w-3.5 mr-1" />
                  Stop
                </Button>
              </>
            ) : (
              <Button
                onClick={handleSubmit}
                disabled={pendingReads > 0 || (!text.trim() && attachments.length === 0)}
                size="sm"
                className="bg-gradient-to-r from-cyan-500 to-blue-600 hover:from-cyan-600 hover:to-blue-700 text-white border-0 disabled:opacity-50"
                title={pendingReads > 0 ? `Loading ${pendingReads} file(s)...` : undefined}
              >
                Send
              </Button>
            )}
            {/* Compact belongs with the ACTIONS (left), not the conversation
                state (right): the right group already carries the model, the
                session stats and the mode. Disabled — with the reason on the
                control — when there is nothing to compact or a turn is live,
                which is exactly when the typed command would refuse.
                While it RUNS the control must read as alive, not dead: the
                shared disabled style dims to 50% opacity, which is exactly what
                made a long compaction look like a broken button, so the busy
                state restores full opacity and tints the label. cn is
                tailwind-merge, so disabled:opacity-100 supersedes the base
                disabled:opacity-50 rather than stacking with it. */}
            {onCompact && (
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => void runCompact()}
                disabled={compactDisabled}
                title={
                  compacting
                    ? "Compacting… the server is summarizing this conversation (it runs a model call, so this can take a while)"
                    : compactBlocked ||
                      "Compact this conversation — frees context; the server decides if it can"
                }
                aria-label="Compact conversation"
                aria-busy={compacting}
                data-testid="ask-compact"
                data-compacting={compacting ? "true" : "false"}
                className={
                  compacting
                    ? "disabled:opacity-100 text-cyan-600 dark:text-cyan-400"
                    : undefined
                }
              >
                {compacting ? (
                  <>
                    <Loader2
                      aria-hidden="true"
                      className="h-3.5 w-3.5 mr-1 animate-spin"
                    />
                    Compacting
                    {compactStartedAt !== null && (
                      <LiveDuration
                        startedAt={compactStartedAt}
                        className="ml-1 font-mono text-xs text-muted-foreground"
                      />
                    )}
                  </>
                ) : (
                  <>
                    <Minimize2 aria-hidden="true" className="h-3.5 w-3.5 mr-1" />
                    Compact
                  </>
                )}
              </Button>
            )}
          </div>
          <div className="flex items-center justify-end gap-2 min-w-0">
            {/* The session stat strip: the ask model as a CLICKABLE chip (it
                opens the model picker), then the numeric stats. Right-aligned
                and immediately BEFORE the mode dropdown (the operator's
                placement ask). The numbers hide first on a narrow box — the chip
                is the CONTROL and must survive. */}
            {/* ALWAYS RENDERED, INCLUDING WHEN NO MODEL IS CONFIGURED — because the chip IS the
                picker. Gating it on `modelRef` was a regression I introduced: with no default Ask
                model set, `modelRef` is empty, so the control disappeared and there was no way to
                choose a model from the conversation at all. The operator: "If no default ask model
                is set, it doesn't show a picker in the conversation. That is the wrong approach. We
                should definitely let people still choose from the conversation if no default is
                set."
                The comment below already said the chip "is the CONTROL and must survive"; the gate
                contradicted it. An empty ref is the state that needs the control MOST, not least. */}
            {/* THE COUNTER APPEARS ONLY AS THE BOUND IS APPROACHED. A count under every sentence is
                noise, and noise is ignored by the time it matters — so it shows over the last fifth, and
                turns red once a send would be refused. Before this the limit was 10,000 and the operator
                met it mid-paste, after the text was already in the box. */}
            {text.length >= CHAR_WARN_AT && (
              <span
                data-testid="composer-char-counter"
                title={`The server refuses a message longer than ${MAX_MESSAGE_CHARS.toLocaleString()} characters.`}
                className={cn(
                  "font-mono text-[11px]",
                  text.length > MAX_MESSAGE_CHARS
                    ? "text-destructive"
                    : "text-muted-foreground",
                )}
              >
                {text.length.toLocaleString()} /{" "}
                {MAX_MESSAGE_CHARS.toLocaleString()}
              </span>
            )}
            <AskModelChip model={modelRef} onModelChange={onModelChange} />
            {statsLine && (
              <span
                className="hidden truncate font-mono text-[11px] text-muted-foreground sm:inline"
                title={metricsLine}
              >
                {statsLine}
              </span>
            )}
            {onFullsendChange && (
              // FULLSEND IS TOGGLEABLE MID-TURN, deliberately, and the `disabled={isStreaming}`
              // that used to be here was a mistake I introduced by reflex: I copied the
              // constraint from the MODEL picker beside it, which really cannot change mid-turn
              // (the running session belongs to the model that opened it). Fullsend has no such
              // constraint — it is a plain flag the consent layer reads at EACH DECISION
              // (internal/askorchicon/consent.go) and the bash guard re-reads per invocation, so a
              // change lands on the very next ask with no session or turn restart.
              //
              // AND MID-TURN IS ITS PRIMARY USE CASE. Nobody thinks "I should turn fullsend on
              // before I start" — you reach for it when you are already mid-task and being asked
              // too often, which is precisely when the operator found it greyed out. The mode
              // dropdown on the same row was never disabled, so the two siblings disagreed about
              // what a running turn allows.
              <FullsendToggle
                on={!!fullsend}
                onChange={onFullsendChange}
              />
            )}
            {/* THE PROJECT PILL SITS BESIDE THE MODE, because they answer the same kind of question
                at the same moment: which persona, and which workspace. It reuses the sidebar's
                ProjectScopeSelect so the option list, the archived marker and the unknown-project
                fallback are decided in ONE place — and it opens LEFTWARD-safe from this row (the
                trigger is the rightmost control in the composer). */}
            {onProjectChange && projectOptions && projectOptions.length > 0 && (
              <ProjectScopeSelect
                options={projectOptions}
                value={projectId}
                onChange={onProjectChange}
                label="Conversation project"
              />
            )}
            {onModeChange && (
              <ModeToggle
                mode={mode}
                onModeChange={onModeChange}
              />
            )}
          </div>
        </div>
      </div>
      <input
        ref={fileInputRef}
        type="file"
        className="hidden"
        accept="image/*,text/*,.json,.md,.mdx,.csv,.pdf,.txt,.yaml,.yml,.html,.css,.js,.ts,.tsx,.go,.py,.rs,.java,.sh,.xml,.log"
        multiple
        onChange={handleFileSelect}
        aria-hidden="true"
        tabIndex={-1}
      />
    </div>
  );
}

// --- Conversation sidebar components ---

interface ConversationItemProps {
  convId: string;
  title: string;
  /** The conversation's project, for the row's move control. */
  projectId?: string;
  /**
   * Builds the row's "move to project" control. A render prop rather than a callback, because the control is a
   * popover with its own open state — constructing it per row is what lets it reuse the SAME component the
   * sidebar header uses, so one place decides the option list, the archived marker and the unknown-project
   * fallback.
   */
  renderMoveControl?: (convId: string, projectId: string) => React.ReactNode;
  lastMessagePreview?: string;
  isActive: boolean;
  isRenaming: boolean;
  // isRunning + onStop surface a running turn on this conversation (server
  // turn_in_flight): a pulsing dot + an always-visible Stop button, so a turn
  // is stoppable from the sidebar even when the conversation isn't the active
  // one (e.g. after a refresh, or a turn started in another tab/device).
  isRunning?: boolean;
  onStop?: () => void;
  renameValue: string;
  renameInputRef: React.MutableRefObject<HTMLInputElement | null>;
  onSelect: () => void;
  onStartRename: (e: React.MouseEvent) => void;
  onSaveRename: () => void;
  onCancelRename: () => void;
  onRenameChange: (value: string) => void;
  onDelete: (e: React.MouseEvent) => void;
  isDragging?: boolean;
  /**
   * selection turns the row into a BULK TARGET: a checkbox, and a click that toggles membership instead
   * of opening the conversation. Absent (the default) leaves the row exactly as it was, so the rail is
   * unchanged until the operator asks to select.
   */
  selection?: {
    checked: boolean;
    onToggle: () => void;
  };
}

function ConversationItem({
  convId,
  title,
  projectId,
  lastMessagePreview,
  isActive,
  isRenaming,
  isRunning = false,
  onStop,
  renameValue,
  renameInputRef,
  onSelect,
  onStartRename,
  onSaveRename,
  onCancelRename,
  onRenameChange,
  onDelete,
  isDragging,
  renderMoveControl,
  selection,
}: ConversationItemProps) {
  const { attributes, listeners, setNodeRef, isDragging: isDndDragging } =
    useDraggable({ id: convId });

  return (
    <div
      ref={setNodeRef}
      className={cn(
        "rounded-md transition-colors group",
        isDndDragging && "z-10 opacity-50",
        isDragging && "opacity-50",
      )}
    >
      <button
        // IN SELECT MODE A CLICK TOGGLES MEMBERSHIP rather than opening the conversation: the operator
        // is building a set, and having a click navigate away mid-selection would lose it.
        // THE ROW STILL OPENS ON CLICK — only the checkbox toggles selection. A row whose whole body
        // became a selection toggle would make opening a conversation impossible once a checkbox was
        // present.
        onClick={onSelect}
        className={cn(
          "w-full text-left rounded-xl p-2.5 text-sm transition border",
          isActive && !selection
            ? "bg-cyan-500/10 border-cyan-500/30 text-foreground"
            : "border-transparent text-muted-foreground hover:bg-accent hover:border-border hover:text-foreground",
          selection?.checked && "bg-accent border-cyan-500/40 text-foreground",
        )}
      >
        <div className="flex items-start gap-2">
          {selection && (
            <input
              type="checkbox"
              checked={selection.checked}
              onChange={selection.onToggle}
              onClick={(e) => e.stopPropagation()}
              aria-label={`Select ${title}`}
              className="mt-0.5 shrink-0"
            />
          )}
          {/* Drag handle */}
          <span
            {...attributes}
            {...listeners}
            className="shrink-0 mt-0.5 cursor-grab active:cursor-grabbing opacity-0 group-hover:opacity-100 text-muted-foreground"
          >
            <GripVertical aria-hidden="true" className="h-3 w-3" />
          </span>
          <div className="flex-1 min-w-0">
            {isRenaming ? (
              <input
                ref={renameInputRef}
                value={renameValue}
                onChange={(e) => onRenameChange(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") onSaveRename();
                  if (e.key === "Escape") onCancelRename();
                }}
                onBlur={onSaveRename}
                onClick={(e) => e.stopPropagation()}
                className="w-full bg-background border rounded px-1 py-0.5 text-sm outline-none focus:ring-1 focus:ring-ring"
              />
            ) : (
              <div className="flex items-center gap-1.5 min-w-0">
                {isRunning && (
                  <span
                    className="shrink-0 relative flex h-1.5 w-1.5"
                    title="Reply in progress"
                  >
                    <span aria-hidden="true" className="animate-ping absolute inline-flex h-full w-full rounded-full bg-sky-400 opacity-75" />
                    <span className="relative inline-flex rounded-full h-1.5 w-1.5 bg-sky-500" />
                  </span>
                )}
                <span className="truncate block flex-1 min-w-0">
                  {conversationDisplayTitle({ title })}
                </span>
                {isRunning && onStop && (
                  <span
                    role="button"
                    tabIndex={0}
                    onClick={(e) => {
                      e.stopPropagation();
                      onStop();
                    }}
                    onKeyDown={(e) => {
                      if (e.key === "Enter" || e.key === " ") {
                        e.preventDefault();
                        e.stopPropagation();
                        onStop();
                      }
                    }}
                    className="shrink-0 cursor-pointer text-destructive hover:text-destructive-foreground"
                    title="Stop this reply"
                  >
                    <Square aria-hidden="true" className="h-3 w-3 fill-current" />
                  </span>
                )}
              </div>
            )}
            {lastMessagePreview && (
              <p className="mt-0.5 text-xs text-muted-foreground truncate">
                {lastMessagePreview}
              </p>
            )}
          </div>
          {!isRenaming && (
            <span className="shrink-0 flex items-center gap-0.5">
              {/* MOVE TO PROJECT — ALWAYS VISIBLE, where rename and delete stay hover-revealed.
                  The sidebar is a SCOPED view rather than one folder per project, so there is no project folder
                  to drag a conversation onto; this control is the only way a chat changes project. The operator,
                  on the version where it was hover-gated: "I also don't think there is currently a gui way to
                  move a conversation to a different project like in the tui." They were right — it existed but
                  only appeared under the pointer, so the affordance was indistinguishable from absent. An action
                  with no other route cannot be hidden behind a hover. */}
              {renderMoveControl?.(convId, projectId ?? "")}
              <span className="flex items-center gap-0.5 opacity-0 group-hover:opacity-100 focus-within:opacity-100">
                <button
                  onClick={onStartRename}
                  className="text-muted-foreground hover:text-foreground"
                  title="Rename"
                >
                  <Pencil aria-hidden="true" className="h-3 w-3" />
                </button>
                <button
                  onClick={onDelete}
                  className="text-muted-foreground hover:text-destructive"
                  title="Delete"
                >
                  <Trash2 aria-hidden="true" className="h-3 w-3" />
                </button>
              </span>
            </span>
          )}
        </div>
      </button>
    </div>
  );
}

/** A shared empty set, so a row list with no selection state still reads safely. */
const EMPTY_CONV_SELECTION: ReadonlySet<string> = new Set<string>();

interface FolderItemProps {
  id: string;
  name: string;
  isCollapsed: boolean;
  isOver: boolean;
  isRenaming: boolean;
  renameValue: string;
  renameInputRef: React.MutableRefObject<HTMLInputElement | null>;
  onToggle: () => void;
  onStartRename: () => void;
  onSaveRename: () => void;
  onCancelRename: () => void;
  onRenameChange: (value: string) => void;
  onDelete: () => void;
  convIds: string[];
  convById: Map<string, Conversation>;
  activeConvId: string | null;
  renamingConvId: string | null;
  convRenameValue: string;
  convRenameInputRef: React.MutableRefObject<HTMLInputElement | null>;
  onSelectConv: (id: string) => void;
  onStartRenameConv: (id: string, title: string, e: React.MouseEvent) => void;
  onSaveRenameConv: (id: string) => void;
  onCancelRenameConv: () => void;
  onRenameConvChange: (value: string) => void;
  onDeleteConv: (id: string, e: React.MouseEvent) => void;
  onStopConv: (id: string) => void;
  activeDragId: string | null;
  /** Builds each member row's "move to project" control — see ConversationItemProps.renderMoveControl. */
  renderMoveControl?: (convId: string, projectId: string) => React.ReactNode;
  /**
   * The conversation ids the rail should show as running — the UNION of the server's polled turnInFlight and
   * this client's own live stream slots (lib/ask-running.ts). Passed down rather than re-derived per row so
   * every list (folded, uncategorized, mobile) reads ONE decision.
   */
  runningIds: Set<string>;
  /**
   * selectionMode + selectedConvIds + toggleConvSelected turn each row into a BULK TARGET. Threaded
   * down rather than read from context, because these components are MODULE-LEVEL: they cannot close
   * over the page's state, and a checkbox that silently could not toggle would be worse than none.
   */
  selectedConvIds?: ReadonlySet<string>;
  toggleConvSelected?: (id: string) => void;
}

function FolderItem({
  id,
  name,
  isCollapsed,
  isOver,
  isRenaming,
  renameValue,
  renameInputRef,
  onToggle,
  onStartRename,
  onSaveRename,
  onCancelRename,
  onRenameChange,
  onDelete,
  convIds,
  convById,
  activeConvId,
  renamingConvId,
  convRenameValue,
  convRenameInputRef,
  onSelectConv,
  onStartRenameConv,
  onSaveRenameConv,
  onCancelRenameConv,
  onRenameConvChange,
  onDeleteConv,
  onStopConv,
  activeDragId,
  renderMoveControl,
  runningIds,
  selectedConvIds = EMPTY_CONV_SELECTION,
  toggleConvSelected,
}: FolderItemProps) {
  const { setNodeRef } = useDroppable({ id });

  return (
    <div
      ref={setNodeRef}
      className={cn(
        "rounded-md transition-colors",
        isOver && "bg-accent/50 ring-1 ring-ring",
      )}
    >
      {/* Folder header */}
      <div className="flex items-center gap-1 px-2 py-1.5 group">
        <button
          onClick={onToggle}
          className="shrink-0 p-0.5 text-muted-foreground hover:text-foreground"
        >
          <ChevronRight
            aria-hidden="true" className={cn(
              "h-3 w-3 transition-transform",
              !isCollapsed && "rotate-90",
            )}
          />
        </button>
        {isRenaming ? (
          <input
            ref={renameInputRef}
            value={renameValue}
            onChange={(e) => onRenameChange(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") onSaveRename();
              if (e.key === "Escape") onCancelRename();
            }}
            onBlur={onSaveRename}
            className="flex-1 bg-background border rounded px-1 py-0.5 text-xs outline-none focus:ring-1 focus:ring-ring"
          />
        ) : (
          <span className="flex-1 text-xs font-medium truncate">{name}</span>
        )}
        {!isRenaming && (
          <span className="shrink-0 flex items-center gap-0.5 opacity-0 group-hover:opacity-100">
            <button
              onClick={onStartRename}
              className="text-muted-foreground hover:text-foreground"
              title="Rename folder"
            >
              <Pencil aria-hidden="true" className="h-3 w-3" />
            </button>
            <button
              onClick={onDelete}
              className="text-muted-foreground hover:text-destructive"
              title="Delete folder"
            >
              <Trash2 aria-hidden="true" className="h-3 w-3" />
            </button>
          </span>
        )}
      </div>

      {/* Folder contents — conversations inside the folder */}
      {!isCollapsed && convIds.length > 0 && (
        <div className="pl-4 space-y-0.5">
          {convIds.map((convId) => {
            const conv = convById.get(convId);
            if (!conv) return null;
            return (
              <ConversationItem
                key={convId}
                convId={convId}
                title={conv.title}
                projectId={conv.projectId ?? ""}
                renderMoveControl={renderMoveControl}
                lastMessagePreview={conv.lastMessagePreview}
                isRunning={runningIds.has(convId)}
                onStop={() => onStopConv(convId)}
                isActive={activeConvId === convId}
                isRenaming={renamingConvId === convId}
                renameValue={convRenameValue}
                renameInputRef={convRenameInputRef}
                onSelect={() => onSelectConv(convId)}
                selection={
                  // ALWAYS ON. There is no select MODE to enter: every row carries a checkbox, so
                  // selecting is a click rather than a state the operator has to discover and remember.
                  toggleConvSelected
                    ? {
                        checked: selectedConvIds.has(convId),
                        onToggle: () => toggleConvSelected(convId),
                      }
                    : undefined
                }
                onStartRename={(e) => onStartRenameConv(convId, conv.title, e)}
                onSaveRename={() => onSaveRenameConv(convId)}
                onCancelRename={onCancelRenameConv}
                onRenameChange={onRenameConvChange}
                onDelete={(e) => onDeleteConv(convId, e)}
                isDragging={activeDragId === convId}
              />
            );
          })}
        </div>
      )}
    </div>
  );
}

interface UncategorizedDropZoneProps {
  id: string;
  convIds: string[];
  convById: Map<string, Conversation>;
  activeConvId: string | null;
  renamingConvId: string | null;
  renameValue: string;
  renameInputRef: React.MutableRefObject<HTMLInputElement | null>;
  onSelectConv: (id: string) => void;
  onStartRenameConv: (id: string, title: string, e: React.MouseEvent) => void;
  onSaveRenameConv: (id: string) => void;
  onCancelRenameConv: () => void;
  onRenameConvChange: (value: string) => void;
  onDeleteConv: (id: string, e: React.MouseEvent) => void;
  onStopConv: (id: string) => void;
  activeDragId: string | null;
  isOver: boolean;
  hasFolders: boolean;
  /** Builds each row's "move to project" control — see ConversationItemProps.renderMoveControl. */
  renderMoveControl?: (convId: string, projectId: string) => React.ReactNode;
  /** See FolderItemProps.runningIds — the union the rail rows read. */
  runningIds: Set<string>;
  /**
   * selectionMode + selectedConvIds + toggleConvSelected turn each row into a BULK TARGET. Threaded
   * down rather than read from context, because these components are MODULE-LEVEL: they cannot close
   * over the page's state, and a checkbox that silently could not toggle would be worse than none.
   */
  selectedConvIds?: ReadonlySet<string>;
  toggleConvSelected?: (id: string) => void;
}

function UncategorizedDropZone({
  id,
  convIds,
  convById,
  activeConvId,
  renamingConvId,
  renameValue,
  renameInputRef,
  onSelectConv,
  onStartRenameConv,
  onSaveRenameConv,
  onCancelRenameConv,
  onRenameConvChange,
  onDeleteConv,
  onStopConv,
  activeDragId,
  isOver,
  hasFolders,
  renderMoveControl,
  runningIds,
  selectedConvIds = EMPTY_CONV_SELECTION,
  toggleConvSelected,
}: UncategorizedDropZoneProps) {
  const { setNodeRef } = useDroppable({ id });

  // Only show the "Uncategorized" label when there are folders (otherwise it's redundant)
  if (convIds.length === 0 && !hasFolders) return null;

  return (
    <div
      ref={setNodeRef}
      className={cn(
        "rounded-md transition-colors",
        isOver && "bg-accent/50 ring-1 ring-ring",
      )}
    >
      {hasFolders && (
        <div className="px-2 py-1.5">
          <span className="text-xs text-muted-foreground">Uncategorized</span>
        </div>
      )}
      {convIds.map((convId) => {
        const conv = convById.get(convId);
        if (!conv) return null;
        return (
          <ConversationItem
            key={convId}
            convId={convId}
            title={conv.title}
            projectId={conv.projectId ?? ""}
            renderMoveControl={renderMoveControl}
            lastMessagePreview={conv.lastMessagePreview}
            isRunning={runningIds.has(convId)}
            onStop={() => onStopConv(convId)}
            isActive={activeConvId === convId}
            isRenaming={renamingConvId === convId}
            renameValue={renameValue}
            renameInputRef={renameInputRef}
            onSelect={() => onSelectConv(convId)}
                selection={
                  // ALWAYS ON. There is no select MODE to enter: every row carries a checkbox, so
                  // selecting is a click rather than a state the operator has to discover and remember.
                  toggleConvSelected
                    ? {
                        checked: selectedConvIds.has(convId),
                        onToggle: () => toggleConvSelected(convId),
                      }
                    : undefined
                }
            onStartRename={(e) => onStartRenameConv(convId, conv.title, e)}
            onSaveRename={() => onSaveRenameConv(convId)}
            onCancelRename={onCancelRenameConv}
            onRenameChange={onRenameConvChange}
            onDelete={(e) => onDeleteConv(convId, e)}
            isDragging={activeDragId === convId}
          />
        );
      })}
    </div>
  );
}

export default AskOrchiconPage;
