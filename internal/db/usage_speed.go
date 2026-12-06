package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// usage_speed.go — the READ side of speed telemetry: the usage rows that carry a timing measurement.
//
// WHY A SEPARATE QUERY AND NOT A FILTER ON ListUsageRecords. The speed aggregate must see the NULL
// rows too (a group whose rows are all unmeasured is still reported, with zero counts, so the UI can
// say "not measured yet" instead of showing 0), while the token/cost read must not. Keeping the two
// SELECT lists apart also keeps this query narrow: it fetches only the columns the reduction needs.

// SpeedSampleMaxRows caps one aggregation window. Averages over an unbounded history are both slow and
// misleading (the model's speed changed), so the query returns the newest rows and says so.
const SpeedSampleMaxRows = 5000

// SpeedSampleFilter scopes ListSpeedSamples. Empty string / zero time = "any" for every field except
// TenantID, which is required (RLS backstop, same contract as ListUsageRecords).
type SpeedSampleFilter struct {
	TenantID    string
	ProjectID   string
	SessionID   string
	ExecutionID string
	TaskID      string
	// AdapterKind, Provider, Model come from splitting a model_ref server-side, exactly as the usage
	// recorder wrote them, so a client's filter matches the rows it describes.
	AdapterKind string
	Provider    string
	Model       string
	StartTime   time.Time
	EndTime     time.Time
	// Limit caps the rows returned; <=0 or > SpeedSampleMaxRows uses SpeedSampleMaxRows.
	Limit int
}

// SpeedSampleRow is one usage row reduced to what the speed aggregate consumes.
type SpeedSampleRow struct {
	WorkerID    string
	WorkerName  string
	AdapterKind string
	Provider    string
	Model       string

	PromptTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	CompletionTokens int64

	// DurationMs, TTFTMs, DecodeMs are nil for a row the adapter could not measure — the NULL in
	// Postgres survives as a nil pointer, which is the whole point (0 would mean "instant").
	DurationMs *int64
	TTFTMs     *int64
	DecodeMs   *int64
}

// ListSpeedSamples returns the newest usage rows matching the filter, with the timing columns as
// nullable pointers. truncated is true when more rows existed than the limit allowed, i.e. the
// averages describe the newest `limit` rows rather than the whole window.
//
// The rows are NOT filtered for NULL timings: "no measured rows in this group" is an answer the
// aggregate needs, and dropping them in SQL would make an unmeasured group disappear instead of
// reporting zero counts.
func ListSpeedSamples(ctx context.Context, tx pgx.Tx, f SpeedSampleFilter) (rows []SpeedSampleRow, truncated bool, err error) {
	if f.TenantID == "" {
		return nil, false, fmt.Errorf("db: list speed samples: tenant_id required")
	}
	limit := f.Limit
	if limit <= 0 || limit > SpeedSampleMaxRows {
		limit = SpeedSampleMaxRows
	}
	// The same LEFT JOIN shape as ListUsageRecords: a usage row's worker comes through its execution,
	// and Ask rows have no execution at all (empty worker id, empty name).
	const q = `SELECT COALESCE(NULLIF(ur.worker_id, ''), ''),
			COALESCE(w.name, ''),
			ur.adapter_kind, ur.provider, ur.model,
			ur.prompt_tokens, ur.cache_read_tokens, ur.cache_write_tokens, ur.completion_tokens,
			ur.duration_ms, ur.ttft_ms, ur.decode_ms
		FROM usage_records ur
		LEFT JOIN worker_executions we ON we.id = ur.execution_id
		LEFT JOIN workers w ON w.id = we.worker_id
		WHERE ur.tenant_id = $1
		  AND ($2 = '' OR ur.project_id = $2)
		  AND ($3 = '' OR ur.session_id = $3)
		  AND ($4 = '' OR ur.execution_id = $4)
		  AND ($5 = '' OR ur.task_id = $5)
		  AND ($6 = '' OR ur.adapter_kind = $6)
		  AND ($7 = '' OR ur.provider = $7)
		  AND ($8 = '' OR ur.model = $8)
		  AND ($9::timestamptz <= 'epoch'::timestamptz OR ur.occurred_at >= $9::timestamptz)
		  AND ($10::timestamptz <= 'epoch'::timestamptz OR ur.occurred_at <  $10::timestamptz)
		ORDER BY ur.occurred_at DESC, ur.id DESC
		LIMIT $11`
	// limit+1 is how truncation is detected without a second COUNT(*) over the same rows.
	res, err := tx.Query(ctx, q,
		f.TenantID, f.ProjectID, f.SessionID, f.ExecutionID, f.TaskID,
		f.AdapterKind, f.Provider, f.Model, f.StartTime, f.EndTime, limit+1,
	)
	if err != nil {
		return nil, false, fmt.Errorf("db: list speed samples: %w", err)
	}
	defer res.Close()

	out := make([]SpeedSampleRow, 0, 64)
	for res.Next() {
		var r SpeedSampleRow
		if err := res.Scan(
			&r.WorkerID, &r.WorkerName, &r.AdapterKind, &r.Provider, &r.Model,
			&r.PromptTokens, &r.CacheReadTokens, &r.CacheWriteTokens, &r.CompletionTokens,
			&r.DurationMs, &r.TTFTMs, &r.DecodeMs,
		); err != nil {
			return nil, false, fmt.Errorf("db: scan speed sample: %w", err)
		}
		out = append(out, r)
	}
	if err := res.Err(); err != nil {
		return nil, false, fmt.Errorf("db: list speed samples: %w", err)
	}
	if len(out) > limit {
		truncated = true
		out = out[:limit]
	}
	return out, truncated, nil
}
