// Package execution implements the ExecutionService Connect handler (docs/07_API_Specification.md
// §3.8).
package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	apiv1connect "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1/apiv1connect"
	"github.com/beardedparrott/orchicon/internal/audit"
	"github.com/beardedparrott/orchicon/internal/auth"
	"github.com/beardedparrott/orchicon/internal/chatlimits"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/eventbus"
	"github.com/beardedparrott/orchicon/internal/scheduler"
	"github.com/beardedparrott/orchicon/internal/tenant"
	"github.com/beardedparrott/orchicon/internal/transcript"
	"github.com/beardedparrott/orchicon/internal/worktree"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Input size bounds (AGENTS.md security standards).
const (
	maxReasonLen    = 1000
	maxToolCatLen   = 63
	maxActorLen     = 200
	approvalTimeout = 5 * time.Minute
)

// Service implements the ExecutionService Connect handler.
type Service struct {
	pool       *db.Pool
	log        *slog.Logger
	subscriber eventbus.Subscriber
	// hub is the single-consumer fan-out every StreamExecutionEvents caller attaches to. See hub.go for
	// why this replaced a per-RPC broker consumer.
	hub *executionHub
	apiv1connect.UnimplementedExecutionServiceHandler

	// sendExecMessage routes a mid-run human message into a live session execution (Stage 3).
	sendExecMessage func(ctx context.Context, execID, message string) error

	// continueSession runs a one-shot follow-up question against a worker's session in place (no new
	// execution/work item), recording the reply into the durable transcript.
	continueSession func(ctx context.Context, opts scheduler.ContinueSessionOpts) (string, error)

	// abortSession stops a live execution's opencode session when a human cancels it (wired to the
	// opencode adapter's AbortExecution).
	abortSession func(ctx context.Context, execID, reason string) error

	// releaseStuck runs the execution-liveness reaper NOW, scoped to one project (the server's
	// *scheduler.ExecutionReaper.ReapProject).
	releaseStuck func(ctx context.Context, projectID string) ([]string, int, error)

	// secretResolver decrypts the secrets a work item attached, so a LOCAL-mode follow-up carries them
	// (see scheduler.TaskReconciler.resolveAttachedSecrets — the same contract, the same service).
	secretResolver scheduler.SecretResolver

	// In-memory approval registry: pending Tier 2 per-tool-call approval requests (docs/05 §7.1).
	mu        sync.Mutex
	approvals map[string]*pendingApproval
}

// SetSendExecutionMessage injects the live-session message router (the dispatcher-resolved
// MessageInjector — any registered adapter kind, not just opencode).
func (s *Service) SetSendExecutionMessage(fn func(ctx context.Context, execID, message string) error) {
	s.sendExecMessage = fn
}

// SetContinueSession injects the in-place follow-up runner (the opencode
// adapter's ContinueSession). Nil = the RPC is unavailable.
func (s *Service) SetContinueSession(fn func(ctx context.Context, opts scheduler.ContinueSessionOpts) (string, error)) {
	s.continueSession = fn
}

// SetSecretResolver injects the attached-secret decrypter used by local-mode follow-ups.
func (s *Service) SetSecretResolver(sr scheduler.SecretResolver) { s.secretResolver = sr }

// SetAbortExecution injects the live-session abort hook (the opencode adapter's AbortExecution).
func (s *Service) SetAbortExecution(fn func(ctx context.Context, execID, reason string) error) {
	s.abortSession = fn
}

// SetReleaseStuckExecutions injects the project-scoped liveness reaper sweep backed by
// scheduler.ExecutionReaper.ReapProject.
func (s *Service) SetReleaseStuckExecutions(fn func(ctx context.Context, projectID string) ([]string, int, error)) {
	s.releaseStuck = fn
}

// pendingApproval tracks a Tier 2 approval request awaiting a human
// decision (docs/05 §7.1, docs/07 §3.8).
type pendingApproval struct {
	request   *apiv1.ApprovalRequest
	createdAt time.Time
	// resolvedCh is closed when the approval is resolved; the value
	// sent is the human's decision (approved + reason).
	resolvedCh chan approvalDecision
}

type approvalDecision struct {
	approved bool
	reason   string
}

var _ apiv1connect.ExecutionServiceHandler = (*Service)(nil)

// New constructs an ExecutionService handler.
func New(pool *db.Pool, log *slog.Logger, sub eventbus.Subscriber) *Service {
	svc := &Service{
		pool:       pool,
		log:        log,
		subscriber: sub,
		approvals:  make(map[string]*pendingApproval),
		hub:        newExecutionHub(log),
	}
	// ONE broker consumer for the plane, for the life of the service. Started here rather than at first
	// attach so the fan-out is warm when the first tab opens, and stopped when the service is closed.
	svc.hub.start(context.Background(), sub)
	return svc
}

// GetExecution returns a single execution by id.
func (s *Service) GetExecution(ctx context.Context, req *connect.Request[apiv1.GetExecutionRequest]) (*connect.Response[apiv1.GetExecutionResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if req.Msg.Id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("id must not be empty"))
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	e, err := db.GetExecution(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		return nil, mapDBError(err)
	}
	p := rowToProto(e)
	s.enrichSystemPrompt(ctx, ttx.Tx, tenantID, p, e)
	s.enrichUsageTotals(ctx, ttx.Tx, tenantID, p, e.ID)
	return connect.NewResponse(&apiv1.GetExecutionResponse{Execution: p}), nil
}

// ListExecutions returns a page of executions, optionally filtered by
// project/task/status.
func (s *Service) ListExecutions(ctx context.Context, req *connect.Request[apiv1.ListExecutionsRequest]) (*connect.Response[apiv1.ListExecutionsResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	f := db.ListExecutionsFilter{
		TenantID:        tenantID,
		PageSize:        int(req.Msg.PageSize),
		AfterID:         req.Msg.PageToken,
		ExcludeFollowUp: true, // hide follow-up executions from the main list
	}
	if req.Msg.ProjectId != nil {
		f.ProjectID = *req.Msg.ProjectId
	}
	if req.Msg.TaskId != nil {
		f.TaskID = *req.Msg.TaskId
	}
	if req.Msg.Status != nil {
		f.Status = execStatusFromProto(*req.Msg.Status)
	}
	if req.Msg.WorkflowRunId != nil {
		f.WorkflowRunID = *req.Msg.WorkflowRunId
	}
	f.Search = req.Msg.Search
	f.SortBy = req.Msg.SortBy
	f.SortOrder = req.Msg.SortOrder
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	execs, err := db.ListExecutions(ctx, ttx.Tx, f)
	if err != nil {
		return nil, mapDBError(err)
	}
	resp := &apiv1.ListExecutionsResponse{}
	// ENRICH THE PAGE IN ONE QUERY, NOT ONE PER ROW.
	ids := make([]string, 0, len(execs))
	for _, e := range execs {
		ids = append(ids, e.ID)
	}
	totals, terr := db.SumUsageForExecutions(ctx, ttx.Tx, tenantID, ids)
	if terr != nil {
		// Best-effort, like every enrichment here: the list still renders from the row's own
		// (write-never) columns rather than failing the whole page over a totals read.
		s.log.Warn("list executions: usage totals", "error", terr)
	}
	for _, e := range execs {
		p := rowToProto(e)
		if t, ok := totals[e.ID]; ok {
			p.TokenUsage = t.Tokens
			p.CostUsd = t.CostUSD
		}
		// It loads the step run's `_prompt` — tens of kilobytes of JSON — and it is a DETAIL-ONLY field:
		// the TUI never reads it.
		resp.Executions = append(resp.Executions, p)
	}
	if len(execs) > 0 {
		resp.NextPageToken = execs[len(execs)-1].ID
	}
	return connect.NewResponse(resp), nil
}

// DeleteExecution hard-deletes an execution. If running, it is cancelled first.
func (s *Service) DeleteExecution(ctx context.Context, req *connect.Request[apiv1.DeleteExecutionRequest]) (*connect.Response[apiv1.DeleteExecutionResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if req.Msg.Id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("id must not be empty"))
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetExecution(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		return nil, mapDBError(err)
	}
	// If still running (not yet terminated), cancel it first.
	if current.Status != domain.ExecutionTerminated && current.Status != domain.ExecutionFailedToStart {
		now := time.Now().UTC()
		_, err := db.UpdateExecution(ctx, ttx.Tx, tenantID, req.Msg.Id, current.Version, db.UpdateExecutionFields{
			Status:      strPtr(domain.ExecutionTerminated),
			HealthState: strPtr(domain.HealthTerminating),
			EndedAt:     &now,
		})
		if err != nil {
			return nil, mapDBError(err)
		}
	}
	// DE-LINK THE SPEND LEDGER BEFORE THE ROW GOES, and this was a real defect rather than tidiness.
	if _, err := db.ClearUsageExecutionIDs(ctx, ttx.Tx, tenantID, req.Msg.Id); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("de-link usage records: %w", err))
	}
	if err := db.DeleteExecution(ctx, ttx.Tx, tenantID, req.Msg.Id); err != nil {
		return nil, mapDBError(err)
	}
	if err := recordAudit(ctx, ttx.Tx, tenantID, "execution.deleted", "execution", current.ID,
		audit.SnapshotStatus(current.Status), nil); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("audit execution.deleted: %w", err))
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("commit: %w", err))
	}
	s.log.Info("execution deleted", "id", req.Msg.Id)
	return connect.NewResponse(&apiv1.DeleteExecutionResponse{}), nil
}

// BatchDeleteExecutions hard-deletes multiple executions by id.
func (s *Service) BatchDeleteExecutions(ctx context.Context, req *connect.Request[apiv1.BatchDeleteExecutionsRequest]) (*connect.Response[apiv1.BatchDeleteExecutionsResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if len(req.Msg.Ids) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("ids must not be empty"))
	}
	if len(req.Msg.Ids) > 100 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("max 100 executions per batch"))
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	var deleted int32
	for _, id := range req.Msg.Ids {
		if id == "" {
			continue
		}
		current, err := db.GetExecution(ctx, ttx.Tx, tenantID, id)
		if err != nil {
			continue
		}
		if current.Status != domain.ExecutionTerminated && current.Status != domain.ExecutionFailedToStart {
			now := time.Now().UTC()
			_, err := db.UpdateExecution(ctx, ttx.Tx, tenantID, id, current.Version, db.UpdateExecutionFields{
				Status:      strPtr(domain.ExecutionTerminated),
				HealthState: strPtr(domain.HealthTerminating),
				EndedAt:     &now,
			})
			if err != nil {
				continue
			}
		}
		// Same de-link as the single path, in the same transaction, for the same reason — the batch path
		// orphaned usage rows identically.
		if _, err := db.ClearUsageExecutionIDs(ctx, ttx.Tx, tenantID, id); err != nil {
			continue
		}
		if err := db.DeleteExecution(ctx, ttx.Tx, tenantID, id); err != nil {
			continue
		}
		deleted++
	}
	if err := recordAudit(ctx, ttx.Tx, tenantID, "execution.batch_deleted", "execution", tenantID,
		nil, audit.Snapshot(map[string]any{"count": deleted, "ids": req.Msg.Ids})); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("audit execution.batch_deleted: %w", err))
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("commit: %w", err))
	}
	s.log.Info("batch executions deleted", "count", deleted)
	return connect.NewResponse(&apiv1.BatchDeleteExecutionsResponse{DeletedCount: deleted}), nil
}

// StreamExecutionEvents is the server-stream RPC that fans out execution events to connected clients
// (docs/07 §4, docs/10 §4).
//
// IT NO LONGER CREATES A BROKER CONSUMER PER CALL. This used to call s.subscriber.Subscribe per RPC,
// and that call does js.CreateOrUpdateConsumer — so every open execution tab registered its OWN
// JetStream consumer on ORCHICON_EVENTS, filtered to the entire `orchicon.events.execution.>` firehose,
// and then threw away every event belonging to another execution inside a Go loop. Six tabs meant six
// server-side consumers each processing every execution event in the tenant; that is what saturated the
// plane and left a newly-opened page stuck on "Loading…" until the execution tab was closed.
//
// Now there is ONE consumer for the plane (executionHub), and this RPC ATTACHES to the fan-out for one
// execution. A hub exists only while someone is watching, and it is RETIRED when the execution reaches a
// terminal status — so this handler RETURNS and the client's socket is released. The stream ends with
// the work, which is the property the Ask turn stream always had and this one did not.
//
// The request keeps its existing shape: `execution_id` selects the hub, `from_sequence` resumes from the
// hub's retained ring (no broker round-trip), and an EMPTY execution_id still streams every execution —
// which is what the TUI's tenant-wide subscriber uses. That last case attaches to a wildcard entry, so
// it costs one in-process subscriber rather than one consumer per execution.
func (s *Service) StreamExecutionEvents(ctx context.Context, req *connect.Request[apiv1.StreamExecutionEventsRequest], stream *connect.ServerStream[apiv1.StreamExecutionEventsResponse]) error {
	if s.subscriber == nil {
		return connect.NewError(connect.CodeUnavailable, errors.New("event streaming is unavailable (NATS subscriber not connected)"))
	}
	var fromSequence int64
	if req.Msg.FromSequence != nil && *req.Msg.FromSequence > 0 {
		fromSequence = *req.Msg.FromSequence
	}

	// An empty execution_id means "every execution" (the TUI's tenant-wide subscription). It attaches to
	// the wildcard hub, which is fed by the same single consumer.
	execID := req.Msg.ExecutionId
	if execID == "" {
		execID = hubAllExecutions
	}

	sub, replay := s.hub.attach(execID, fromSequence)
	defer s.hub.detach(execID, sub)

	send := func(ev execEvent) error {
		evt, err := parseExecutionEvent(ev.data)
		if err != nil {
			s.log.Warn("failed to parse execution event", "execution", ev.execID, "error", err)
			return nil
		}
		return stream.Send(&apiv1.StreamExecutionEventsResponse{
			Event:    evt,
			Sequence: ev.sequence,
		})
	}

	// The retained window first: a tab that opens mid-run is not blind to what it missed since the
	// transcript's last flush. The durable transcript supplies everything older, and the frontend merges
	// the two (SessionChatPane: transcript history + only the live events newer than it).
	for _, ev := range replay {
		if err := send(ev); err != nil {
			return err
		}
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-sub.ch:
			if !ok {
				// The hub retired (terminal status, or this subscriber fell behind). Returning ENDS the
				// RPC, which is what releases the tab's socket without anyone closing the tab.
				return nil
			}
			if err := send(ev); err != nil {
				return err
			}
		}
	}
}

// PauseExecution transitions a running execution to checkpointing
// (docs/03 §6). Best-effort in v0.1 CLI mode (docs/04 §6.1).
func (s *Service) PauseExecution(ctx context.Context, req *connect.Request[apiv1.PauseExecutionRequest]) (*connect.Response[apiv1.PauseExecutionResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if req.Msg.Id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("id must not be empty"))
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetExecution(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		return nil, mapDBError(err)
	}
	if current.Status != domain.ExecutionRunning && current.Status != domain.ExecutionHealthy {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("execution must be running to pause (status=%s)", current.Status))
	}
	updated, err := db.UpdateExecution(ctx, ttx.Tx, tenantID, req.Msg.Id, current.Version, db.UpdateExecutionFields{
		Status:      strPtr(domain.ExecutionTerminating),
		HealthState: strPtr(domain.HealthTerminating),
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	if err := enqueueExecEvent(ctx, ttx.Tx, "execution.control", updated, map[string]any{"action": "pause"}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := recordAudit(ctx, ttx.Tx, tenantID, "execution.paused", "execution", updated.ID,
		audit.SnapshotStatus(current.Status), audit.SnapshotStatus(updated.Status)); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("audit execution.paused: %w", err))
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("commit: %w", err))
	}
	s.log.Info("execution paused", "id", updated.ID)
	return connect.NewResponse(&apiv1.PauseExecutionResponse{Execution: rowToProto(updated)}), nil
}

// ResumeExecution transitions a checkpointed execution back to running
// (docs/03 §6).
func (s *Service) ResumeExecution(ctx context.Context, req *connect.Request[apiv1.ResumeExecutionRequest]) (*connect.Response[apiv1.ResumeExecutionResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if req.Msg.Id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("id must not be empty"))
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetExecution(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		return nil, mapDBError(err)
	}
	if current.Status != domain.ExecutionTerminating {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("execution must be paused to resume (status=%s)", current.Status))
	}
	updated, err := db.UpdateExecution(ctx, ttx.Tx, tenantID, req.Msg.Id, current.Version, db.UpdateExecutionFields{
		Status:      strPtr(domain.ExecutionRunning),
		HealthState: strPtr(domain.HealthHealthy),
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	if err := enqueueExecEvent(ctx, ttx.Tx, "execution.control", updated, map[string]any{"action": "resume"}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := recordAudit(ctx, ttx.Tx, tenantID, "execution.resumed", "execution", updated.ID,
		audit.SnapshotStatus(current.Status), audit.SnapshotStatus(updated.Status)); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("audit execution.resumed: %w", err))
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("commit: %w", err))
	}
	s.log.Info("execution resumed", "id", updated.ID)
	return connect.NewResponse(&apiv1.ResumeExecutionResponse{Execution: rowToProto(updated)}), nil
}

// CancelExecution transitions an execution to terminated (docs/03 §6).
func (s *Service) CancelExecution(ctx context.Context, req *connect.Request[apiv1.CancelExecutionRequest]) (*connect.Response[apiv1.CancelExecutionResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if req.Msg.Id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("id must not be empty"))
	}
	reason, err := validateTextField(req.Msg.Reason, maxReasonLen, "reason")
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetExecution(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		return nil, mapDBError(err)
	}
	if current.Status == domain.ExecutionTerminated {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("execution is already terminated"))
	}
	now := time.Now().UTC()
	updated, err := db.UpdateExecution(ctx, ttx.Tx, tenantID, req.Msg.Id, current.Version, db.UpdateExecutionFields{
		Status:      strPtr(domain.ExecutionTerminated),
		HealthState: strPtr(domain.HealthTerminating),
		EndedAt:     &now,
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	if err := enqueueExecEvent(ctx, ttx.Tx, "execution.control", updated, map[string]any{"action": "cancel", "reason": reason}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := recordAudit(ctx, ttx.Tx, tenantID, "execution.cancelled", "execution", updated.ID,
		audit.SnapshotStatus(current.Status), audit.SnapshotStatus(updated.Status)); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("audit execution.cancelled: %w", err))
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("commit: %w", err))
	}
	// The execution row is now terminal.
	if s.abortSession != nil {
		if cerr := s.abortSession(ctx, updated.ID, reason); cerr != nil {
			s.log.Warn("cancel execution: abort live session failed", "execution", updated.ID, "reason", reason, "error", cerr)
		}
	}
	s.log.Info("execution cancelled", "id", updated.ID, "reason", reason)
	return connect.NewResponse(&apiv1.CancelExecutionResponse{Execution: rowToProto(updated)}), nil
}

// ReleaseStuckExecutions runs the execution-liveness reaper now, scoped to one project, and reports
// what it released.
func (s *Service) ReleaseStuckExecutions(ctx context.Context, req *connect.Request[apiv1.ReleaseStuckExecutionsRequest]) (*connect.Response[apiv1.ReleaseStuckExecutionsResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if req.Msg.ProjectId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("project_id must not be empty"))
	}
	reason, err := validateTextField(req.Msg.Reason, maxReasonLen, "reason")
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	if s.releaseStuck == nil {
		return nil, connect.NewError(connect.CodeUnimplemented,
			errors.New("execution liveness reaping is not available on this plane"))
	}

	released, examined, err := s.releaseStuck(ctx, req.Msg.ProjectId)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("release stuck executions: %w", err))
	}

	// Audit the act, not just the outcome, and do it AFTER the sweep so the record names what was
	// actually released.
	if len(released) > 0 {
		ttx, terr := s.pool.BeginTenantTx(ctx, tenantID)
		if terr != nil {
			return nil, connect.NewError(connect.CodeInternal, terr)
		}
		defer ttx.Rollback(ctx)
		if aerr := recordAudit(ctx, ttx.Tx, tenantID, "execution.stuck_released", "project", req.Msg.ProjectId,
			nil, nil); aerr != nil {
			s.log.Warn("release stuck executions: audit failed", "project", req.Msg.ProjectId, "error", aerr)
		} else if cerr := ttx.Commit(ctx); cerr != nil {
			s.log.Warn("release stuck executions: audit commit failed", "project", req.Msg.ProjectId, "error", cerr)
		}
	}
	s.log.Warn("released stuck executions", "project", req.Msg.ProjectId, "examined", examined,
		"released", len(released), "reason", reason)
	return connect.NewResponse(&apiv1.ReleaseStuckExecutionsResponse{
		ReleasedIds: released,
		Examined:    int32(examined),
	}), nil
}

// CheckpointNow requests an immediate checkpoint from the adapter (docs/04 §5).
func (s *Service) CheckpointNow(ctx context.Context, req *connect.Request[apiv1.CheckpointNowRequest]) (*connect.Response[apiv1.CheckpointNowResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if req.Msg.Id == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("id must not be empty"))
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	current, err := db.GetExecution(ctx, ttx.Tx, tenantID, req.Msg.Id)
	if err != nil {
		return nil, mapDBError(err)
	}
	// In v0.1, the checkpoint is a coarse reference.
	checkpointRef := fmt.Sprintf("checkpoint-%s-%d", current.ID, time.Now().Unix())
	updated, err := db.UpdateExecution(ctx, ttx.Tx, tenantID, req.Msg.Id, current.Version, db.UpdateExecutionFields{
		CheckpointRef: &checkpointRef,
	})
	if err != nil {
		return nil, mapDBError(err)
	}
	if err := enqueueExecEvent(ctx, ttx.Tx, "execution.checkpoint", updated, map[string]any{"checkpoint_ref": checkpointRef}); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if err := recordAudit(ctx, ttx.Tx, tenantID, "execution.checkpointed", "execution", updated.ID,
		nil, audit.Snapshot(map[string]any{"checkpoint_ref": checkpointRef})); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("audit execution.checkpointed: %w", err))
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("commit: %w", err))
	}
	s.log.Info("execution checkpoint requested", "id", updated.ID, "checkpoint_ref", checkpointRef)
	return connect.NewResponse(&apiv1.CheckpointNowResponse{
		Execution:     rowToProto(updated),
		CheckpointRef: checkpointRef,
	}), nil
}

// ApproveToolCall resolves a Tier 2 per-tool-call approval request (docs/05 §7.1, docs/07 §3.8).
func (s *Service) ApproveToolCall(ctx context.Context, req *connect.Request[apiv1.ApproveToolCallRequest]) (*connect.Response[apiv1.ApproveToolCallResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	if req.Msg.RequestId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("request_id must not be empty"))
	}
	reason, err := validateTextField(req.Msg.Reason, maxReasonLen, "reason")
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	s.mu.Lock()
	pending, ok := s.approvals[req.Msg.RequestId]
	s.mu.Unlock()
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("approval request not found (it may have expired or already been resolved)"))
	}
	// Signal the decision to the adapter's Execute stream.
	select {
	case pending.resolvedCh <- approvalDecision{approved: req.Msg.Approved, reason: reason}:
	default:
		// Channel already has a decision (double-resolve); treat as
		// already resolved.
	}
	pending.request.Resolved = true
	pending.request.Approved = req.Msg.Approved
	pending.request.Reason = reason
	s.mu.Lock()
	delete(s.approvals, req.Msg.RequestId)
	s.mu.Unlock()
	s.recordApprovalAudit(ctx, tenantID, req.Msg.Approved, pending.request.ExecutionId)
	s.log.Info("tool call approved", "request_id", req.Msg.RequestId, "approved", req.Msg.Approved)
	return connect.NewResponse(&apiv1.ApproveToolCallResponse{Approval: pending.request}), nil
}

// recordApprovalAudit writes the tool-call approval/rejection row in a short tenant tx
// (ApproveToolCall resolves an in-memory registry entry and has no state mutation to share a tx.
func (s *Service) recordApprovalAudit(ctx context.Context, tenantID string, approved bool, executionID string) {
	action := "execution.tool_call_rejected"
	if approved {
		action = "execution.tool_call_approved"
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		s.log.Error("audit: begin tx", "error", err, "action", action)
		return
	}
	defer ttx.Rollback(ctx)
	if err := recordAudit(ctx, ttx.Tx, tenantID, action, "execution", executionID,
		nil, audit.Snapshot(map[string]any{"approved": approved})); err != nil {
		s.log.Error("audit: record", "error", err, "action", action)
		return
	}
	if err := ttx.Commit(ctx); err != nil {
		s.log.Error("audit: commit", "error", err, "action", action)
	}
}

// PendingApprovalRequests returns the unresolved, unexpired Tier 2 approval requests the store is
// holding, with no execution filter. GetOpsSnapshot consumes it through an injected function so the
// Ops Deck sees the same pending approvals ExecutionService.ListPendingApprovals answers with.
func (s *Service) PendingApprovalRequests() []*apiv1.ApprovalRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*apiv1.ApprovalRequest, 0, len(s.approvals))
	for _, p := range s.approvals {
		// Expire stale approvals.
		if time.Since(p.createdAt) > approvalTimeout {
			continue
		}
		out = append(out, p.request)
	}
	return out
}

// ListPendingApprovals returns unresolved Tier 2 approval requests for
// the tenant (optionally scoped to an execution).
func (s *Service) ListPendingApprovals(ctx context.Context, req *connect.Request[apiv1.ListPendingApprovalsRequest]) (*connect.Response[apiv1.ListPendingApprovalsResponse], error) {
	resp := &apiv1.ListPendingApprovalsResponse{}
	for _, r := range s.PendingApprovalRequests() {
		if req.Msg.ExecutionId != nil && r.ExecutionId != *req.Msg.ExecutionId {
			continue
		}
		resp.Approvals = append(resp.Approvals, r)
	}
	return connect.NewResponse(resp), nil
}

// CreateFollowUpExecution appends the user's follow-up message to the execution's conversation and
// creates a child work item so the worker processes the follow-up.
func (s *Service) CreateFollowUpExecution(ctx context.Context, req *connect.Request[apiv1.CreateFollowUpExecutionRequest]) (*connect.Response[apiv1.CreateFollowUpExecutionResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	msg := req.Msg
	if msg.ExecutionId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("execution_id must not be empty"))
	}
	q := strings.TrimSpace(msg.Message)
	if q == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("message must not be empty"))
	}
	if err := chatlimits.TooLong(q); err != nil {
		return nil, err
	}

	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)

	// 1. Get the previous execution and its task.
	prevExec, err := db.GetExecution(ctx, ttx.Tx, tenantID, msg.ExecutionId)
	if err != nil {
		return nil, mapDBError(err)
	}
	task, err := db.GetWorkItem(ctx, ttx.Tx, tenantID, prevExec.TaskID)
	if err != nil {
		return nil, mapDBError(err)
	}

	// 2. Build the follow-up composite prompt.
	var prevComposite string
	if len(task.PromptContext) > 0 {
		var pc struct {
			Composite string `json:"composite"`
		}
		if err := json.Unmarshal(task.PromptContext, &pc); err == nil {
			prevComposite = strings.TrimSpace(pc.Composite)
		}
	}
	var followUpPrompt strings.Builder
	followUpPrompt.WriteString("# Follow-up task\n\n")
	followUpPrompt.WriteString("This is a follow-up to a previous execution. Continue from where the previous work left off.\n\n")
	if prevComposite != "" {
		followUpPrompt.WriteString("## Previous context\n\n")
		followUpPrompt.WriteString(prevComposite)
		followUpPrompt.WriteString("\n\n")
	}
	output := strings.TrimSpace(prevExec.Output)
	if output != "" {
		followUpPrompt.WriteString("## Previous execution output\n\n")
		if len(output) > 32000 {
			output = output[:32000] + "\n\n*(truncated — previous output was longer)*"
		}
		followUpPrompt.WriteString(output)
		followUpPrompt.WriteString("\n\n")
	}
	followUpPrompt.WriteString("## Follow-up question\n\n")
	followUpPrompt.WriteString(q)
	followUpPrompt.WriteString("\n\n")
	followUpPrompt.WriteString("# Instructions\n\n")
	followUpPrompt.WriteString("Complete the follow-up task above. Continue from where the previous execution left off. When you have finished, end your response with the literal line `ORCHICON WORKER SUMMARY:` followed by one short paragraph summarizing what you did.\n\n")

	promptCtx, err := json.Marshal(map[string]string{"composite": followUpPrompt.String()})
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("marshal prompt context: %w", err))
	}

	// 3.
	resultsJSON, _ := json.Marshal(map[string]string{
		"_parent_execution_id": msg.ExecutionId,
		"_follow_up_message":   q,
		"_is_follow_up":        "true",
	})
	// Workflow-first: standalone dispatch is retired, so the follow-up item must be workflow-BOUND to
	// be dispatchable — the TaskReconciler's only remaining non-step-run dispatch path is "a.
	followUpWorkflowID := task.WorkflowID
	if followUpWorkflowID == nil || *followUpWorkflowID == "" {
		return nil, connect.NewError(connect.CodeFailedPrecondition,
			fmt.Errorf("Cannot start a follow-up for %q: its work item has no workflow bound, so nothing would execute the follow-up. Bind a workflow to the item first.", task.Title))
	}
	newWI := db.WorkItemRow{
		ID:                db.NewID(),
		TenantID:          tenantID,
		ProjectID:         task.ProjectID,
		ParentID:          &task.ID,
		Kind:              domain.WorkItemKindTask,
		Title:             fmt.Sprintf("Follow-up: %s", strings.TrimSpace(task.Title)),
		Status:            domain.WorkItemReady,
		WorkflowID:        followUpWorkflowID,
		AssignedWorkerRef: task.AssignedWorkerRef,
		Priority:          task.Priority,
		PromptContext:     promptCtx,
		Results:           resultsJSON,
	}
	if _, err := db.CreateWorkItem(ctx, ttx.Tx, newWI); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("create follow-up work item: %w", err))
	}

	// 4. Append the user's message to the original execution's
	// conversation so it appears immediately in the UI.
	conv := prevExec.Conversation
	if len(conv) == 0 {
		conv = []byte("[]")
	}
	var entries []map[string]any
	if err := json.Unmarshal(conv, &entries); err != nil {
		entries = []map[string]any{}
	}
	entries = append(entries, map[string]any{
		"role":       "user",
		"content":    q,
		"type":       "follow_up",
		"created_at": time.Now().UTC().Format(time.RFC3339),
	})
	updatedConv, err := json.Marshal(entries)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("marshal conversation: %w", err))
	}
	if _, err := db.UpdateExecution(ctx, ttx.Tx, tenantID, msg.ExecutionId, prevExec.Version, db.UpdateExecutionFields{
		Conversation: &updatedConv,
	}); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil, connect.NewError(connect.CodeNotFound, errors.New("execution not found or version conflict"))
		}
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("update execution conversation: %w", err))
	}
	if err := recordAudit(ctx, ttx.Tx, tenantID, "execution.follow_up_created", "execution", msg.ExecutionId,
		nil, audit.Snapshot(map[string]any{"work_item_id": newWI.ID})); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("audit execution.follow_up_created: %w", err))
	}

	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("commit: %w", err))
	}

	s.log.Info("follow-up created",
		"execution", msg.ExecutionId,
	)

	return connect.NewResponse(&apiv1.CreateFollowUpExecutionResponse{}), nil
}

// RegisterApproval creates a pending Tier 2 approval request in the in-memory registry.
func (s *Service) RegisterApproval(req *apiv1.ApprovalRequest) <-chan approvalDecision {
	pending := &pendingApproval{
		request:    req,
		createdAt:  time.Now(),
		resolvedCh: make(chan approvalDecision, 1),
	}
	s.mu.Lock()
	s.approvals[req.RequestId] = pending
	s.mu.Unlock()
	return pending.resolvedCh
}

// --- helpers ---------------------------------------------------------------

// recordAudit writes an actor-based audit row in the caller's tx, resolving the actor from the
// request context.
func recordAudit(ctx context.Context, tx pgx.Tx, tenantID, action, targetType, targetID string, before, after json.RawMessage) error {
	e := auth.ActorFromContext(ctx)
	if e.TenantID == "" {
		e.TenantID = tenantID
	}
	e.Action = action
	e.TargetType = targetType
	e.TargetID = targetID
	e.Before = before
	e.After = after
	return audit.Record(ctx, tx, e)
}

func enqueueExecEvent(ctx context.Context, tx pgx.Tx, eventType string, e db.ExecutionRow, extra map[string]any) error {
	evt := map[string]any{
		"event_type":        eventType,
		"tenant_id":         e.TenantID,
		"execution_id":      e.ID,
		"task_id":           e.TaskID,
		"project_id":        e.ProjectID,
		"worker_id":         e.WorkerID,
		"worker_version":    e.WorkerVersion,
		"status":            e.Status,
		"health_state":      e.HealthState,
		"aggregate_type":    "execution",
		"aggregate_id":      e.ID,
		"aggregate_version": e.Version,
		"occurred_at":       time.Now().UTC().Format(time.RFC3339Nano),
	}
	for k, v := range extra {
		evt[k] = v
	}
	payload, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("marshal execution event payload: %w", err)
	}
	row := db.OutboxRow{
		TenantID:      e.TenantID,
		EventType:     eventType,
		AggregateType: "execution",
		AggregateID:   e.ID,
		AggregateVer:  e.Version,
		Payload:       payload,
		OccurredAt:    time.Now().UTC(),
	}
	return db.EnqueueOutbox(ctx, tx, row)
}

// parseExecutionEvent decodes the JSON event payload from the outbox/NATS
// into an ExecutionEvent proto message.
func parseExecutionEvent(data []byte) (*apiv1.ExecutionEvent, error) {
	var env struct {
		EventType   string `json:"event_type"`
		TenantID    string `json:"tenant_id"`
		ExecutionID string `json:"execution_id"`
		TaskID      string `json:"task_id"`
		Status      string `json:"status"`
		HealthState string `json:"health_state"`
		OccurredAt  string `json:"occurred_at"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("parse execution event: %w", err)
	}
	evt := &apiv1.ExecutionEvent{
		EventId:     "",
		EventType:   eventTypeToProto(env.EventType),
		TenantId:    env.TenantID,
		ExecutionId: env.ExecutionID,
		Payload:     data,
	}
	if t, err := time.Parse(time.RFC3339Nano, env.OccurredAt); err == nil {
		evt.OccurredAt = timestamppb.New(t)
	}
	return evt, nil
}

func requireTenant(ctx context.Context) (string, error) {
	id := tenant.FromContext(ctx)
	if id == "" {
		return "", errors.New("no tenant in context")
	}
	return id, nil
}

func mapDBError(err error) error {
	if errors.Is(err, db.ErrNotFound) {
		return connect.NewError(connect.CodeNotFound, errors.New("execution not found"))
	}
	return connect.NewError(connect.CodeInternal, err)
}

func validateTextField(s string, max int, field string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max {
		return "", fmt.Errorf("%s must be at most %d characters", field, max)
	}
	return s, nil
}

func execStatusToProto(status string) apiv1.ExecutionStatus {
	switch status {
	case domain.ExecutionDispatching:
		return apiv1.ExecutionStatus_EXECUTION_STATUS_DISPATCHING
	case domain.ExecutionRunning:
		return apiv1.ExecutionStatus_EXECUTION_STATUS_RUNNING
	case domain.ExecutionHealthy:
		return apiv1.ExecutionStatus_EXECUTION_STATUS_HEALTHY
	case domain.ExecutionStalled:
		return apiv1.ExecutionStatus_EXECUTION_STATUS_STALLED
	case domain.ExecutionUnhealthy:
		return apiv1.ExecutionStatus_EXECUTION_STATUS_UNHEALTHY
	case domain.ExecutionTerminating:
		return apiv1.ExecutionStatus_EXECUTION_STATUS_TERMINATING
	case domain.ExecutionTerminated:
		return apiv1.ExecutionStatus_EXECUTION_STATUS_TERMINATED
	case domain.ExecutionFailedToStart:
		return apiv1.ExecutionStatus_EXECUTION_STATUS_FAILED_TO_START
	case domain.ExecutionSucceeded:
		return apiv1.ExecutionStatus_EXECUTION_STATUS_SUCCEEDED
	case domain.ExecutionFailed:
		return apiv1.ExecutionStatus_EXECUTION_STATUS_FAILED
	default:
		return apiv1.ExecutionStatus_EXECUTION_STATUS_UNSPECIFIED
	}
}

func execStatusFromProto(status apiv1.ExecutionStatus) string {
	switch status {
	case apiv1.ExecutionStatus_EXECUTION_STATUS_DISPATCHING:
		return domain.ExecutionDispatching
	case apiv1.ExecutionStatus_EXECUTION_STATUS_RUNNING:
		return domain.ExecutionRunning
	case apiv1.ExecutionStatus_EXECUTION_STATUS_HEALTHY:
		return domain.ExecutionHealthy
	case apiv1.ExecutionStatus_EXECUTION_STATUS_STALLED:
		return domain.ExecutionStalled
	case apiv1.ExecutionStatus_EXECUTION_STATUS_UNHEALTHY:
		return domain.ExecutionUnhealthy
	case apiv1.ExecutionStatus_EXECUTION_STATUS_TERMINATING:
		return domain.ExecutionTerminating
	case apiv1.ExecutionStatus_EXECUTION_STATUS_TERMINATED:
		return domain.ExecutionTerminated
	case apiv1.ExecutionStatus_EXECUTION_STATUS_FAILED_TO_START:
		return domain.ExecutionFailedToStart
	case apiv1.ExecutionStatus_EXECUTION_STATUS_SUCCEEDED:
		return domain.ExecutionSucceeded
	case apiv1.ExecutionStatus_EXECUTION_STATUS_FAILED:
		return domain.ExecutionFailed
	default:
		return ""
	}
}

func healthStateToProto(state string) apiv1.HealthState {
	switch state {
	case domain.HealthHealthy:
		return apiv1.HealthState_HEALTH_STATE_HEALTHY
	case domain.HealthStalled:
		return apiv1.HealthState_HEALTH_STATE_STALLED
	case domain.HealthUnhealthy:
		return apiv1.HealthState_HEALTH_STATE_UNHEALTHY
	case domain.HealthTerminating:
		return apiv1.HealthState_HEALTH_STATE_TERMINATING
	default:
		return apiv1.HealthState_HEALTH_STATE_UNSPECIFIED
	}
}

func eventTypeToProto(eventType string) apiv1.ExecutionEventType {
	// Map the `execution.<status>` lifecycle events from updateExecStatus.
	switch eventType {
	case "execution.ready", "execution.dispatching", "execution.created":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_STARTED
	case "execution.running":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_TELEMETRY
	case "execution.terminated":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_RESULT
	case "execution.unhealthy", "execution.failed_to_start":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_ERROR
	case "execution.healthy":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_HEALTH
	case "execution.stalled":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_HEALTH
	case "execution.tool_call":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_TOOL_CALL
	case "execution.text":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_TELEMETRY
	case "execution.checkpoint":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_CHECKPOINT
	case "execution.approval_request":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_APPROVAL_REQUEST
	case "execution.control":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_CONTROL
	case "execution.artifact":
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_ARTIFACT
	default:
		return apiv1.ExecutionEventType_EXECUTION_EVENT_TYPE_UNSPECIFIED
	}
}

func rowToProto(e db.ExecutionRow) *apiv1.WorkerExecution {
	p := &apiv1.WorkerExecution{
		Id:             e.ID,
		TenantId:       e.TenantID,
		ProjectId:      e.ProjectID,
		TaskId:         e.TaskID,
		WorkerId:       e.WorkerID,
		WorkerVersion:  int32(e.WorkerVersion),
		Status:         execStatusToProto(e.Status),
		HealthState:    healthStateToProto(e.HealthState),
		TokenUsage:     e.TokenUsage,
		CostUsd:        e.CostUSD,
		Version:        int32(e.Version),
		WorkflowRunId:  e.WorkflowRunID,
		WorkflowStepId: e.WorkflowStepID,
		WorkflowName:   e.WorkflowName,
		WorkerName:     e.WorkerName,
		Iteration:      int32(e.Iteration),
	}
	if e.AdapterID != nil {
		p.AdapterId = *e.AdapterID
	}
	if e.StartedAt != nil {
		p.StartedAt = timestamppb.New(*e.StartedAt)
	}
	if e.EndedAt != nil {
		p.EndedAt = timestamppb.New(*e.EndedAt)
	}
	if e.CheckpointRef != nil {
		p.CheckpointRef = *e.CheckpointRef
	}
	if e.RecoveryID != nil {
		p.RecoveryId = *e.RecoveryID
	}
	if e.ErrorMessage != "" {
		p.ErrorMessage = e.ErrorMessage
	}
	if e.Output != "" {
		p.Output = e.Output
	}
	if len(e.Conversation) > 0 {
		p.Conversation = e.Conversation
	}
	if e.WorktreeStatus != nil {
		p.WorktreeStatus = *e.WorktreeStatus
	}
	if e.WorktreeBranch != nil {
		p.WorktreeBranch = *e.WorktreeBranch
	}
	if e.WorktreePath != nil {
		p.WorktreePath = *e.WorktreePath
	}
	if e.PrURL != nil {
		p.PrUrl = *e.PrURL
	}
	if e.PrState != nil {
		p.PrState = *e.PrState
	}
	return p
}

// enrichUsageTotals fills the execution's tokenUsage/costUsd from the usage-records sum (the AI
// Gateway dual-write source of truth).
func (s *Service) enrichUsageTotals(ctx context.Context, tx pgx.Tx, tenantID string, p *apiv1.WorkerExecution, executionID string) {
	if p == nil || executionID == "" {
		return
	}
	tokens, cost, err := db.SumUsageForExecution(ctx, tx, tenantID, executionID)
	if err != nil {
		s.log.Warn("usage totals unavailable, leaving row values", "execution", executionID, "error", err)
		return
	}
	p.TokenUsage = tokens
	p.CostUsd = cost
}

// enrichSystemPrompt resolves the ACTUAL system prompt the execution was dispatched with — the
// workflow step run's `_prompt` (per-step composite).
func (s *Service) enrichSystemPrompt(ctx context.Context, tx pgx.Tx, tenantID string, p *apiv1.WorkerExecution, e db.ExecutionRow) {
	if p == nil || e.WorkflowRunID == "" || e.WorkflowStepID == "" {
		return
	}
	sr, err := db.GetWorkflowStepRunByExecution(ctx, tx, tenantID, e.ID)
	if err != nil {
		// Best-effort: a missing step-run link (e.g. legacy direct
		// dispatch) just leaves system_prompt empty.
		return
	}
	var meta struct {
		Prompt string `json:"_prompt"`
	}
	if err := json.Unmarshal(sr.Result, &meta); err != nil || meta.Prompt == "" {
		return
	}
	p.SystemPrompt = meta.Prompt
}

// SendExecutionMessage injects a mid-run human message into a LIVE worker session.
func (s *Service) SendExecutionMessage(ctx context.Context, req *connect.Request[apiv1.SendExecutionMessageRequest]) (*connect.Response[apiv1.SendExecutionMessageResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	msg := req.Msg
	if msg.ExecutionId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("execution_id must not be empty"))
	}
	if strings.TrimSpace(msg.Message) == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("message must not be empty"))
	}
	if err := chatlimits.TooLong(msg.Message); err != nil {
		return nil, err
	}
	if s.sendExecMessage == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("session transport not available"))
	}
	if err := s.sendExecMessage(ctx, msg.ExecutionId, msg.Message); err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	s.recordMessageAudit(ctx, tenantID, msg.ExecutionId, "execution.message_sent")
	return connect.NewResponse(&apiv1.SendExecutionMessageResponse{}), nil
}

// recordMessageAudit writes a session-message audit row in a short tenant tx.
func (s *Service) recordMessageAudit(ctx context.Context, tenantID, executionID, action string) {
	if tenantID == "" {
		return
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		s.log.Error("audit: begin tx", "error", err, "action", action)
		return
	}
	defer ttx.Rollback(ctx)
	if err := recordAudit(ctx, ttx.Tx, tenantID, action, "execution", executionID, nil, nil); err != nil {
		s.log.Error("audit: record", "error", err, "action", action)
		return
	}
	if err := ttx.Commit(ctx); err != nil {
		s.log.Error("audit: commit", "error", err, "action", action)
	}
}

// GetExecutionSession returns the durable session transcript for an execution — the full
// conversation (goal, nudges, human messages, assistant text, tool calls, reasoning, steps.
func (s *Service) GetExecutionSession(ctx context.Context, req *connect.Request[apiv1.GetExecutionSessionRequest]) (*connect.Response[apiv1.GetExecutionSessionResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	msg := req.Msg
	if msg.ExecutionId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("execution_id must not be empty"))
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)
	parts, err := db.ListExecutionSessionParts(ctx, ttx.Tx, tenantID, msg.ExecutionId, int(msg.Limit), msg.BeforeSeq)
	if err != nil {
		return nil, mapDBError(err)
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	resp := &apiv1.GetExecutionSessionResponse{}
	for _, p := range parts {
		resp.Parts = append(resp.Parts, &apiv1.ExecutionSessionPart{
			Seq:       p.Seq,
			Kind:      p.Kind,
			Payload:   p.Payload,
			CreatedAt: timestamppb.New(p.CreatedAt),
		})
	}
	return connect.NewResponse(resp), nil
}

// ContinueExecutionSession runs a one-shot follow-up question against a worker's session IN PLACE —
// no new execution, work item, or workflow state is created.
func (s *Service) ContinueExecutionSession(ctx context.Context, req *connect.Request[apiv1.ContinueExecutionSessionRequest]) (*connect.Response[apiv1.ContinueExecutionSessionResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	msg := req.Msg
	if msg.ExecutionId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("execution_id must not be empty"))
	}
	if strings.TrimSpace(msg.Message) == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("message must not be empty"))
	}
	if err := chatlimits.TooLong(msg.Message); err != nil {
		return nil, err
	}
	if s.continueSession == nil {
		return nil, connect.NewError(connect.CodeUnimplemented, errors.New("session transport not available"))
	}

	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)

	exec, err := db.GetExecution(ctx, ttx.Tx, tenantID, msg.ExecutionId)
	if err != nil {
		return nil, mapDBError(err)
	}
	version, err := db.GetLatestWorkerVersion(ctx, ttx.Tx, tenantID, exec.WorkerID, true)
	if err != nil {
		s.log.Warn("follow-up: worker version", "worker", exec.WorkerID, "error", err)
	}
	projectDir := ""
	if proj, perr := db.GetProject(ctx, ttx.Tx, tenantID, exec.ProjectID); perr == nil {
		projectDir = proj.ProjectDir
	}
	parts, err := db.ListExecutionSessionParts(ctx, ttx.Tx, tenantID, msg.ExecutionId, 0, 0)
	if err != nil {
		return nil, mapDBError(err)
	}
	// THE TRANSACTION STAYS OPEN until the work item below has been read. It used to be committed here, so
	// the GetWorkItem read ran on a CLOSED tx, failed, and its error was swallowed by `werr == nil` — every
	// follow-up silently lost the item's runtime image, execution mode and MCP denylist (and, now, its
	// attached secrets).

	// Resolve the run's runtime image so the follow-up system prompt can open with the same stable
	// prompt prefix as the original composite prompt — the shared head carries the worker identity.
	runtimeImage := ""
	executionMode := db.ExecutionModeRuntime
	var wiTitle, wiContext string
	wiContextWindow := 0
	var wiDisabledMCP, wiSecretIDs []string
	if wi, werr := db.GetWorkItem(ctx, ttx.Tx, tenantID, exec.TaskID); werr == nil {
		runtimeImage = wi.RuntimeImage
		wiTitle = wi.Title
		wiContext = wi.Description
		wiContextWindow = wi.ContextWindow
		wiDisabledMCP = wi.DisabledMCPServerList()
		wiSecretIDs = wi.SecretIDList()
		// The follow-up turn's honest prompt must agree with where the ORIGINAL run executed, so it uses
		// the SAME resolver as dispatch (item override -> project -> tenant default) — never a second.
		executionMode = db.EffectiveExecutionMode(ctx, ttx.Tx, tenantID, wi.ExecutionMode, wi.ProjectID)
	} else {
		s.log.Warn("follow-up: work item unreadable — continuing without its runtime image, execution mode, MCP denylist or secrets",
			"execution", msg.ExecutionId, "task", exec.TaskID, "error", werr)
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	// The secrets the operator attached to the item, for a LOCAL-mode follow-up (a runtime-mode follow-up
	// never routes to the container, and its container env is gone with the run). Failed LOUD: continuing
	// the worker without the credential it was started with would fail later with no obvious cause.
	var followUpSecrets map[string]string
	if executionMode == db.ExecutionModeLocal && len(wiSecretIDs) > 0 {
		if s.secretResolver == nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition,
				fmt.Errorf("the work item attaches %d secret(s) but this plane's secrets store is unavailable", len(wiSecretIDs)))
		}
		vals, serr := s.secretResolver.DecryptForInjection(ctx, tenantID, wiSecretIDs)
		if serr != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("resolve attached secrets: %w", serr))
		}
		followUpSecrets = vals
	}
	context, sessionID, serveURL, servePassword, recordedAdapterKind := renderSessionContext(parts)
	systemPrompt := composeFollowUpPrompt(version, runtimeImage, executionMode)
	startSeq := int64(0)
	for _, p := range parts {
		if p.Seq > startSeq {
			startSeq = p.Seq
		}
	}
	startSeq++ // next seq after the original run

	worktreePath := ""
	if exec.WorktreePath != nil {
		worktreePath = *exec.WorktreePath
	}
	// A terminal run's worktree is reaped; re-attach its surviving branch so the follow-up can act on it
	// rather than resume in the operator's checkout.
	if worktreePath != "" {
		branch := ""
		if exec.WorktreeBranch != nil {
			branch = *exec.WorktreeBranch
		}
		restored, werr := ensureFollowUpWorktree(ctx, projectDir, worktreePath, branch)
		if werr != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, werr)
		}
		worktreePath = restored
	}

	reply, err := s.continueSession(ctx, scheduler.ContinueSessionOpts{
		DisabledMCPServers: wiDisabledMCP,
		Secrets:            followUpSecrets,
		ExecutionID:        msg.ExecutionId,
		TenantID:           tenantID,
		SystemPrompt:       systemPrompt,
		ModelRef:           version.ModelRef,
		ProjectDir:         projectDir,
		Message:            msg.Message,
		Context:            context,
		SessionID:          sessionID,
		ServeURL:           serveURL,
		ServePassword:      servePassword,
		AdapterKind:        recordedAdapterKind,
		WorkerID:           exec.WorkerID,
		StartSeq:           startSeq,
		WorktreePath:       worktreePath,
		RuntimeImage:       runtimeImage,
		RuntimeWorkflowID:  exec.WorkflowRunID,
		ExecutionMode:      executionMode,
		WorkerName:         exec.WorkerName,
		ProjectID:          exec.ProjectID,
		TaskID:             exec.TaskID,
		Goal:               wiTitle,
		AcceptanceCriteria: wiContext,
		ContextWindow:      int64(wiContextWindow),
	})
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err)
	}
	s.recordMessageAudit(ctx, tenantID, msg.ExecutionId, "execution.session_continued")
	return connect.NewResponse(&apiv1.ContinueExecutionSessionResponse{Reply: reply}), nil
}

// GetExecutionTodos returns the worker's most recent todo list for an execution.
//
// The list is scoped to THIS execution: the run-state todo snapshot (<projectDir>/.orchicon/<runID>/
// todos.json) is only counted when this execution wrote it — validated against its started_at /
// ended_at versus the file's mtime — and otherwise the execution's own transcript tool_use parts win.
// An execution with no todowrite of its own therefore reports an empty list, so a resumed workflow run
// does not open with the previous execution's all-completed todos still crossed off.
func (s *Service) GetExecutionTodos(ctx context.Context, req *connect.Request[apiv1.GetExecutionTodosRequest]) (*connect.Response[apiv1.GetExecutionTodosResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	msg := req.Msg
	if msg.ExecutionId == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("execution_id must not be empty"))
	}
	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)

	snap, snapMod, started, ended, snapOK := runStateTodos(ctx, ttx.Tx, tenantID, msg.ExecutionId)
	// Fast path: the snapshot belongs to THIS execution, so it is the authoritative (and only) source
	// for todowrites the transcript parser may not recognise. Skip the parts query entirely.
	if snapOK && snapshotBelongsTo(snapMod, started, ended) {
		if err := ttx.Commit(ctx); err != nil {
			return nil, connect.NewError(connect.CodeInternal, err)
		}
		return connect.NewResponse(&apiv1.GetExecutionTodosResponse{Todos: todosFromSnapshot(snap)}), nil
	}

	parts, err := db.LatestToolUseParts(ctx, ttx.Tx, tenantID, msg.ExecutionId, 1000)
	if err != nil {
		return nil, mapDBError(err)
	}
	if err := ttx.Commit(ctx); err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	return connect.NewResponse(&apiv1.GetExecutionTodosResponse{
		Todos: selectExecutionTodos(snap, snapMod, snapOK, started, ended, parts),
	}), nil
}

// runStateTodos resolves an execution to its run's run-state todo snapshot, together with the
// execution's own lifetime and the snapshot file's modification time.
//
// The snapshot file lives at <projectDir>/.orchicon/<runID>/todos.json and is keyed by RUN, so every
// execution on a run would otherwise see its predecessor's final list — a resumed run opens with the
// previous step's all-completed todos already crossed off. The caller validates ownership with
// snapshotBelongsTo (started/ended vs the file's mtime) before trusting `items`.
func runStateTodos(ctx context.Context, tx pgx.Tx, tenantID, execID string) (
	items []worktree.TodoItem, mod time.Time, started, ended *time.Time, ok bool) {
	exec, err := db.GetExecution(ctx, tx, tenantID, execID)
	if err != nil || exec.WorkflowRunID == "" {
		return nil, time.Time{}, nil, nil, false
	}
	run, err := db.GetWorkflowRun(ctx, tx, tenantID, exec.WorkflowRunID)
	if err != nil || run.ProjectID == "" {
		return nil, time.Time{}, nil, nil, false
	}
	proj, err := db.GetProject(ctx, tx, tenantID, run.ProjectID)
	if err != nil || proj.ProjectDir == "" {
		return nil, time.Time{}, nil, nil, false
	}
	items, mod, ok = worktree.ReadRunTodoSnapshotStat(worktree.RunStateDir(proj.ProjectDir, run.ID))
	if !ok {
		return nil, time.Time{}, nil, nil, false
	}
	return items, mod, exec.StartedAt, exec.EndedAt, true
}

// composeFollowUpPrompt rebuilds the worker's composed system prompt for a follow-up session
// (mirrors the TaskReconciler's composeSystemPrompt).
func composeFollowUpPrompt(v db.WorkerVersionRow, runtimeImage, executionMode string) string {
	var sb strings.Builder
	sb.WriteString(db.StablePromptPrefix(runtimeImage, executionMode))
	if v.Role == "" && v.Skills == "" && v.Behavior == "" && v.AgentsMD == "" {
		if v.SystemPrompt != "" {
			sb.WriteString("\n\n")
			sb.WriteString(v.SystemPrompt)
		}
		return sb.String()
	}
	var parts []string
	add := func(heading, content string) {
		c := strings.TrimSpace(content)
		if c == "" {
			return
		}
		parts = append(parts, "# "+heading+"\n\n"+c)
	}
	add("Role", v.Role)
	add("Skills", v.Skills)
	add("Behavior", v.Behavior)
	add("AGENTS.md", v.AgentsMD)
	sb.WriteString("\n\n")
	sb.WriteString(strings.Join(parts, "\n\n"))
	return sb.String()
}

// renderSessionContext renders the durable transcript into a readable chronological context for a
// follow-up seed and extracts the original session identity (session_info part).
func renderSessionContext(parts []db.SessionPart) (context, sessionID, serveURL, servePassword, adapterKind string) {
	for _, p := range parts {
		var pl struct {
			SID   string `json:"session_id"`
			SURL  string `json:"serve_url"`
			AKind string `json:"adapter_kind"`
		}
		_ = json.Unmarshal(p.Payload, &pl)
		if pl.SID != "" {
			sessionID = pl.SID
		}
		if pl.SURL != "" {
			serveURL = pl.SURL
		}
		if pl.AKind != "" {
			adapterKind = pl.AKind
		}
	}
	return transcript.RenderParts(parts, 60000, 2000, "\n…(conversation truncated)\n"), sessionID, serveURL, servePassword, adapterKind
}

func strPtr(s string) *string { return &s }
