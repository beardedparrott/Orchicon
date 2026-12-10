package aigateway

import (
	"context"
	"fmt"
	"time"

	"connectrpc.com/connect"
	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/adapter"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/speed"
	"github.com/beardedparrott/orchicon/internal/speed/speedpb"
)

// speed_summary.go — GetSpeedSummary: the aggregation half of speed telemetry (child 2).
//
// WHY THE AVERAGE IS COMPUTED HERE AND NOT IN SQL. The rate of a row is not derivable from the row's
// columns without repeating the speed math (which window a rate uses depends on whether that adapter
// observed per-request timings), and an average of rates must not become a rate of averages. So the
// rows come back raw — NULLs as nil pointers — and internal/speed.Aggregate does the reduction. One
// function, one answer, for every client.

// speedWindowDefault is the window applied when the caller gives no scope and no explicit range:
// "recent speed" means the last week, not the whole history of a table.
const speedWindowDefault = 7 * 24 * time.Hour

// GetSpeedSummary averages stored speed timings per group, with a sample count per figure.
//
// An unset average is "not measured" and stays unset on the wire (proto3 optional) — never 0 — so a
// client has three states to render: measured, partially measured, and nothing recorded.
func (s *Service) GetSpeedSummary(ctx context.Context, req *connect.Request[apiv1.GetSpeedSummaryRequest]) (*connect.Response[apiv1.GetSpeedSummaryResponse], error) {
	tenantID, err := requireTenant(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	filter := db.SpeedSampleFilter{
		TenantID:    tenantID,
		ProjectID:   req.Msg.ProjectId,
		SessionID:   req.Msg.SessionId,
		ExecutionID: req.Msg.ExecutionId,
		TaskID:      req.Msg.TaskId,
		// One worker's rows: the execution page's "this worker/model average" beside this execution's
		// own figure. Deliberately NOT part of the `scoped` check below — a worker average is still
		// "recent speed", so it keeps the 7-day default window rather than reading a whole table.
		WorkerID:  req.Msg.WorkerId,
		StartTime: tsToTime(req.Msg.Start),
		EndTime:   tsToTime(req.Msg.End),
	}

	// The model ref is split SERVER-SIDE with the same two helpers the usage recorder used when it
	// wrote the row, so the filter cannot disagree with the rows it describes (a client that guessed
	// would ask for provider="claude-x/opus" and match nothing).
	if ref := req.Msg.ModelRef; ref != "" {
		filter.AdapterKind = adapter.AdapterKind(ref)
		provider, model, ok := adapter.SplitForServe(ref)
		if !ok {
			return nil, connect.NewError(connect.CodeInvalidArgument,
				fmt.Errorf("aigateway: model_ref %q cannot be split into provider/model", ref))
		}
		filter.Provider = provider
		filter.Model = model
	}

	// Unscoped and undated: default to the recent window rather than an unbounded history.
	scoped := filter.SessionID != "" || filter.ExecutionID != "" || filter.TaskID != ""
	if !scoped && filter.StartTime.IsZero() && filter.EndTime.IsZero() {
		now := time.Now().UTC()
		filter.StartTime = now.Add(-speedWindowDefault)
		filter.EndTime = now
	}

	ttx, err := s.pool.BeginTenantTx(ctx, tenantID)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}
	defer ttx.Rollback(ctx)

	rows, truncated, err := db.ListSpeedSamples(ctx, ttx.Tx, filter)
	if err != nil {
		return nil, connect.NewError(connect.CodeInternal, err)
	}

	// THE row→input mapping, and the SAME function the Ops snapshot uses (db.SpeedSampleRow.Sample),
	// which is why this RPC and a lane cannot read the same rows into different figures. The
	// per-request answer comes from the one resolver the write side used, so an undeclared kind
	// withholds the prefill figure instead of inventing it.
	samples := make([]speed.Sample, 0, len(rows))
	for _, r := range rows {
		samples = append(samples, r.Sample(adapter.PerRequestTiming(r.AdapterKind)))
	}

	by := speedpb.GroupByFromProto(req.Msg.GroupBy)
	summaries := speed.Aggregate(samples, by)

	out := &apiv1.GetSpeedSummaryResponse{
		Groups:      make([]*apiv1.SpeedSummary, 0, len(summaries)),
		WindowStart: optTimestamp(filter.StartTime),
		WindowEnd:   optTimestamp(filter.EndTime),
		Truncated:   truncated,
	}
	for i := range summaries {
		out.Groups = append(out.Groups, speedpb.ToProto(&summaries[i]))
	}
	return connect.NewResponse(out), nil
}
