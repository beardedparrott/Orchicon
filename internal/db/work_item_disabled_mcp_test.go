package db_test

import (
	"context"
	"os"
	"reflect"
	"testing"

	assets "github.com/beardedparrott/orchicon"
	"github.com/beardedparrott/orchicon/internal/db"
	"github.com/beardedparrott/orchicon/internal/domain"
	"github.com/beardedparrott/orchicon/internal/migrate"
)

func TestDisabledMCPServerListDecode(t *testing.T) {
	if got := (db.WorkItemRow{}).DisabledMCPServerList(); got != nil {
		t.Fatalf("empty = %v", got)
	}
	if got := (db.WorkItemRow{DisabledMCPServers: []byte("[]")}).DisabledMCPServerList(); got != nil {
		t.Fatalf("[] = %v", got)
	}
	if got := (db.WorkItemRow{DisabledMCPServers: []byte("not json")}).DisabledMCPServerList(); got != nil {
		t.Fatalf("bad = %v", got)
	}
	got := (db.WorkItemRow{DisabledMCPServers: []byte(`["a","B"]`)}).DisabledMCPServerList()
	if !reflect.DeepEqual(got, []string{"a", "B"}) {
		t.Fatalf("got %v", got)
	}
}

func TestWorkItemDisabledMCPServersRoundTrip(t *testing.T) {
	dsn := os.Getenv("ORCHICON_TEST_DSN")
	if dsn == "" {
		t.Skip("ORCHICON_TEST_DSN not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := migrate.Run(ctx, pool, assets.MigrationsFS, assets.MigrationsDir); err != nil {
		t.Fatal(err)
	}
	tenant := "tnt_dev"
	ttx, err := pool.BeginTenantTx(ctx, tenant)
	if err != nil {
		t.Fatal(err)
	}
	defer ttx.Rollback(ctx)
	proj, err := db.CreateProject(ctx, ttx.Tx, db.ProjectRow{
		ID: db.NewID(), TenantID: tenant, Name: "dmcp", Slug: "dmcp-" + db.NewID(), Status: domain.ProjectActive, Goals: []byte("[]"), ProjectDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	db.CleanupProject(t, pool, tenant, proj.ID)
	mk := func(dis []byte) db.WorkItemRow {
		w, err := db.CreateWorkItem(ctx, ttx.Tx, db.WorkItemRow{
			ID: db.NewID(), TenantID: tenant, ProjectID: proj.ID, Kind: domain.WorkItemKindTask, Title: "t", Description: "d",
			AcceptanceCriteria: "ac", Status: domain.WorkItemPending, Priority: 1, DisabledMCPServers: dis,
		})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	a := mk(nil)
	if string(a.DisabledMCPServers) != "[]" || a.DisabledMCPServerList() != nil {
		t.Fatalf("nil create stored %q", a.DisabledMCPServers)
	}
	b := mk([]byte(`["aseprite"]`))
	got, err := db.GetWorkItem(ctx, ttx.Tx, tenant, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.DisabledMCPServerList(), []string{"aseprite"}) {
		t.Fatalf("read back %v", got.DisabledMCPServerList())
	}
	empty := []byte("[]")
	up, err := db.UpdateWorkItem(ctx, ttx.Tx, tenant, b.ID, got.Version, db.UpdateWorkItemFields{DisabledMCPServers: &empty})
	if err != nil {
		t.Fatal(err)
	}
	if up.DisabledMCPServerList() != nil {
		t.Fatalf("clear left %v", up.DisabledMCPServerList())
	}
}
