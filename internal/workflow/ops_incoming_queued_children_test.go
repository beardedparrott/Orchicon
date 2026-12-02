package workflow

import (
	"context"
	"testing"
	"time"

	apiv1 "github.com/beardedparrott/orchicon/api/gen/go/orchicon/api/v1"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
)

// TestOpsIncomingQueuedSequenceChildren pins the membership source the Ops Deck was missing.
//
// THE REPORTED FAULT: the tenant had one live sequence (a running parent with two pending children)
// and the deck said "0 incoming / 0 queued" while the Schedules page listed both children as
// upcoming. The Schedules page derives them client-side (queuedSequenceChildren,
// frontend/src/lib/schedules-model.ts:80 and internal/tui/screens/execution/schedules.go:641); the
// snapshot had no equivalent predicate, so ListIncomingWorkItems returned nothing and
// OpsVitals.Queued — which counts kind=="queued" rows — stayed 0.
//
// WHY THE ASSERTIONS ARE DELTAS. The shared fixture already contributes its own ready-status items
// to INCOMING (the epic and the feature carry status ready with no bound run, which the original
// queued branch matches on purpose). Pinning absolute counts would make this test fail for a reason
// that has nothing to do with sequences, so it snapshots the world first and asserts what the
// sequence ADDS.
func TestOpsIncomingQueuedSequenceChildren(t *testing.T) {
	pool := opsTestPool(t)
	f := seedOpsFixture(t, pool)

	before := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{})

	// The sequence: a running parent with NO bound run of its own, an already-succeeded child, two
	// pending children (the queued remainder), and a third pending item whose parent is NOT in
	// flight — that last one must stay out, or every parked chain would flood the deck.
	const (
		parentID    = "wi_ops_seq_parent"
		doneChildID = "wi_ops_seq_child_done"
		child1ID    = "wi_ops_seq_child_1"
		child2ID    = "wi_ops_seq_child_2"
		parkedID    = "wi_ops_seq_parked"
		parkedChild = "wi_ops_seq_parked_child"
		laneParent  = "wi_ops_lane_parent"
		laneChild   = "wi_ops_lane_parent_child"
	)
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: parentID, TenantID: f.tenantID, ProjectID: f.projectA,
		Kind: domain.WorkItemKindTask, Title: "Chain In Flight", Status: domain.WorkItemRunning,
	})
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: doneChildID, TenantID: f.tenantID, ProjectID: f.projectA, ParentID: strptr(parentID),
		Kind: domain.WorkItemKindSubtask, Title: "Chain Child Done", Status: domain.WorkItemSucceeded,
	})
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: child1ID, TenantID: f.tenantID, ProjectID: f.projectA, ParentID: strptr(parentID),
		Kind: domain.WorkItemKindSubtask, Title: "Chain Child One", Status: domain.WorkItemPending,
	})
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: child2ID, TenantID: f.tenantID, ProjectID: f.projectA, ParentID: strptr(parentID),
		Kind: domain.WorkItemKindSubtask, Title: "Chain Child Two", Status: domain.WorkItemPending,
	})
	// A PARKED chain: pending parent, pending child. Nothing is executing it, so it is not incoming.
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: parkedID, TenantID: f.tenantID, ProjectID: f.projectA,
		Kind: domain.WorkItemKindTask, Title: "Chain Parked", Status: domain.WorkItemPending,
	})
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: parkedChild, TenantID: f.tenantID, ProjectID: f.projectA, ParentID: strptr(parkedID),
		Kind: domain.WorkItemKindSubtask, Title: "Parked Child", Status: domain.WorkItemPending,
	})
	// A parent that CARRIES a run is an ordinary lane, not a chain: its pending children are not
	// "queued behind the sequence", they are just unstarted.
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: laneParent, TenantID: f.tenantID, ProjectID: f.projectA,
		Kind: domain.WorkItemKindTask, Title: "Lane Parent", Status: domain.WorkItemRunning,
		WorkflowRunID: f.runRunningID,
	})
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: laneChild, TenantID: f.tenantID, ProjectID: f.projectA, ParentID: strptr(laneParent),
		Kind: domain.WorkItemKindSubtask, Title: "Lane Parent Child", Status: domain.WorkItemPending,
	})

	after := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{})

	// The two pending children of the in-flight chain are INCOMING, as queued.
	for _, id := range []string{child1ID, child2ID} {
		row := opsFindIncoming(after, id)
		if row == nil {
			t.Fatalf("pending child %s of an in-flight sequence is missing from INCOMING; incoming = %s",
				id, opsIncomingString(after))
		}
		if row.GetKind() != "queued" {
			t.Errorf("incoming %s kind = %q, want %q", id, row.GetKind(), "queued")
		}
		if row.GetAt() == nil {
			t.Errorf("incoming %s carries no `at` — the row cannot be sorted or rendered", id)
		}
	}

	// THE HEADLINE NUMBER. OpsVitals.Queued counts kind=="queued" rows, so it must move by exactly
	// the two children — this is the "0 queued" the operator saw at the top of the deck.
	if got, want := after.GetVitals().GetQueued(), before.GetVitals().GetQueued()+2; got != want {
		t.Errorf("vitals.queued = %d, want %d (before=%d, two queued children added) — incoming = %s",
			got, want, before.GetVitals().GetQueued(), opsIncomingString(after))
	}

	// Exactly two rows joined: nothing else about the world changed.
	if got, want := len(after.GetIncoming()), len(before.GetIncoming())+2; got != want {
		t.Errorf("incoming row count = %d, want %d (before=%d); incoming = %s",
			got, want, len(before.GetIncoming()), opsIncomingString(after))
	}
	if got, want := after.GetVitals().GetNeedsAttention(), before.GetVitals().GetNeedsAttention(); got != want {
		t.Errorf("vitals.needs_attention moved from %d to %d — a queued child must not be attention",
			want, got)
	}

	// The already-succeeded child is NOT queued, and the sequence PARENT is not incoming either: the
	// parent is not work waiting behind something, it is the thing doing the waiting.
	for _, id := range []string{doneChildID, parentID} {
		if opsFindIncoming(after, id) != nil {
			t.Errorf("%s must not be incoming; incoming = %s", id, opsIncomingString(after))
		}
	}
	// A parked chain and a lane-bound parent's child stay out. Without these two the predicate would
	// be "pending with a parent", which is every parked backlog in the tenant.
	for _, id := range []string{parkedChild, laneChild} {
		if opsFindIncoming(after, id) != nil {
			t.Errorf("%s must NOT be incoming (its parent is not an in-flight sequence); incoming = %s",
				id, opsIncomingString(after))
		}
	}

	// No row may appear twice: the children match only the new branch, but the union must be exact.
	seen := map[string]int{}
	for _, r := range after.GetIncoming() {
		seen[r.GetWorkItemId()]++
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("work item %s appears %d times in INCOMING", id, n)
		}
	}

	// The project filter still applies to the new branch.
	scoped := opsCallSnapshot(t, pool, f.tenantID, &apiv1.GetOpsSnapshotRequest{ProjectId: f.projectB})
	for _, id := range []string{child1ID, child2ID} {
		if opsFindIncoming(scoped, id) != nil {
			t.Errorf("project-B filter leaked project-A queued child %s", id)
		}
	}
}

// TestListIncomingWorkItemsQueuedChildrenAskCount pins that the new membership source costs no extra
// round-trip: the children are found by an EXISTS subquery inside the query that was already being
// issued, so the snapshot's constant query count is intact.
func TestListIncomingWorkItemsQueuedChildrenAskCount(t *testing.T) {
	pool := opsTestPool(t)
	f := seedOpsFixture(t, pool)

	parent := "wi_ops_count_parent"
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: parent, TenantID: f.tenantID, ProjectID: f.projectA,
		Kind: domain.WorkItemKindTask, Title: "Counted Chain", Status: domain.WorkItemRunning,
	})
	for _, id := range []string{"wi_ops_count_c1", "wi_ops_count_c2", "wi_ops_count_c3"} {
		opsSeedWorkItem(t, pool, db.WorkItemRow{
			ID: id, TenantID: f.tenantID, ProjectID: f.projectA, ParentID: strptr(parent),
			Kind: domain.WorkItemKindSubtask, Title: "Counted Child", Status: domain.WorkItemPending,
		})
	}

	// The rows really are returned by the query, not by some later pass.
	ctx := context.Background()
	var got []string
	ttx, err := pool.BeginTenantTx(ctx, f.tenantID)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	defer ttx.Rollback(ctx)
	rows, err := db.ListIncomingWorkItems(ctx, ttx.Tx, f.tenantID, "", time.Now().UTC().Add(-time.Minute),
		time.Now().UTC().Add(24*time.Hour), 201)
	if err != nil {
		t.Fatalf("ListIncomingWorkItems: %v", err)
	}
	for _, w := range rows {
		if w.ParentID != nil && *w.ParentID == parent {
			got = append(got, w.ID)
		}
	}
	if len(got) != 3 {
		t.Errorf("ListIncomingWorkItems returned %d of the chain's 3 pending children (%v)", len(got), got)
	}

	// The query count is unchanged by how many children the chain has: that is what shipping the
	// predicate as an EXISTS rather than a second SELECT buys.
	before := opsQueryCount(t, pool, f.tenantID)
	more := "wi_ops_count_c4"
	opsSeedWorkItem(t, pool, db.WorkItemRow{
		ID: more, TenantID: f.tenantID, ProjectID: f.projectA, ParentID: strptr(parent),
		Kind: domain.WorkItemKindSubtask, Title: "Counted Child", Status: domain.WorkItemPending,
	})
	after := opsQueryCount(t, pool, f.tenantID)
	if before != after {
		t.Errorf("query count changed from %d to %d when the chain grew — the children cost a round-trip",
			before, after)
	}
}
