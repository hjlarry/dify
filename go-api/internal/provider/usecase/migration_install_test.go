package usecase

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type migrationDaemon struct {
	Daemon
	active   []domain.Object
	response domain.Object
	results  []domain.Object
	posts    []domain.InstallRequest
}

func (d *migrationDaemon) Tasks(context.Context, string, int, int) ([]domain.Object, error) {
	return d.active, nil
}
func (d *migrationDaemon) Install(_ context.Context, _ string, request domain.InstallRequest) (domain.Object, error) {
	d.posts = append(d.posts, request)
	return d.response, nil
}
func (d *migrationDaemon) Task(context.Context, string, string) (domain.Object, error) {
	if len(d.results) == 0 {
		return nil, errors.New("unexpected poll")
	}
	r := d.results[0]
	d.results = d.results[1:]
	return r, nil
}

type migrationStore struct {
	domain.Store
	invalidated []string
}

func (s *migrationStore) InvalidatePluginCatalog(_ context.Context, tenant string) {
	s.invalidated = append(s.invalidated, tenant)
}

func TestMigrationInstallBatch(t *testing.T) {
	tenant, task := uuid.NewString(), uuid.NewString()
	ids := []string{"org/model:1.0.1@0123456789abcdef0123456789abcdef", "org/tool:2.0.2@abcdef0123456789abcdef0123456789"}
	state := func(status, a, b string) domain.Object {
		return domain.Object{"id": task, "tenant_id": tenant, "status": status, "plugins": []any{
			domain.Object{"plugin_unique_identifier": ids[1], "source": "marketplace", "status": b},
			domain.Object{"plugin_unique_identifier": ids[0], "source": "marketplace", "status": a},
		}}
	}
	d := &migrationDaemon{response: domain.Object{"all_installed": true}}
	store := &migrationStore{}
	s := Service{Daemon: d, Store: store}
	if failed, err := s.installMigrationBatch(t.Context(), tenant, ids); err != nil || len(failed) > 0 || len(d.posts) != 1 || !slices.Equal(d.posts[0].IDs, ids) || d.posts[0].Source != "marketplace" || d.posts[0].Metas[1]["plugin_unique_identifier"] != ids[1] {
		t.Fatal(failed, err)
	}
	d.active = []domain.Object{state("running", "pending", "running")}
	d.results = []domain.Object{state("failed", "failed", "running"), state("failed", "failed", "success")}
	if failed, err := s.installMigrationBatch(t.Context(), tenant, ids); err != nil || !slices.Equal(failed, ids[:1]) || len(d.posts) != 1 || len(d.results) != 0 || !slices.Equal(store.invalidated, []string{tenant, tenant}) {
		t.Fatal("failed to rejoin partial task", failed, err)
	}
	d.active = nil
	d.response = domain.Object{"all_installed": false, "task_id": task}
	good := state("success", "success", "success")
	if _, err := s.installMigrationBatch(t.Context(), tenant, append(ids, ids...)); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal("duplicate request")
	}
	for _, bad := range []string{"id", "tenant", "status", "duplicate", "missing", "source"} {
		result := state("success", "success", "success")
		rows := result["plugins"].([]any)
		switch bad {
		case "id":
			result["id"] = uuid.NewString()
		case "tenant":
			result["tenant_id"] = uuid.NewString()
		case "status":
			result["status"] = "failed"
		case "duplicate":
			rows[0] = rows[1]
		case "missing":
			result["plugins"] = rows[:1]
		case "source":
			rows[0].(domain.Object)["source"] = "package"
		}
		d.results = []domain.Object{result}
		if _, err := s.installMigrationBatch(t.Context(), tenant, ids); !errors.Is(err, domain.ErrProtocol) {
			t.Fatal(bad, err)
		}
	}
	d.results = []domain.Object{good}
	if failed, err := s.installMigrationBatch(t.Context(), tenant, ids); err != nil || len(failed) > 0 {
		t.Fatal(failed, err)
	}
	posts := len(d.posts)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d.results = []domain.Object{state("running", "running", "pending")}
	if _, err := s.installMigrationBatch(ctx, tenant, ids); !errors.Is(err, context.Canceled) || len(d.posts) != posts {
		t.Fatal(err)
	}
}

type migrationCleanup struct {
	Daemon
	tenant, key string
	rows        []domain.Object
	calls       int
	leftover    bool
}

func (d *migrationCleanup) ByPluginIDs(ctx context.Context, tenant string, ids []string) ([]domain.Object, error) {
	if tenant != d.tenant || !slices.Equal(ids, []string{"org/demo"}) || ctx.Err() != nil {
		return nil, domain.ErrProtocol
	}
	return d.rows, nil
}
func (d *migrationCleanup) Uninstall(ctx context.Context, tenant, installation string) (bool, error) {
	d.calls++
	if tenant != d.tenant || installation != d.key || ctx.Err() != nil {
		return false, domain.ErrProtocol
	}
	if !d.leftover {
		d.rows = nil
	}
	return true, nil
}

func TestMigrationReleaseGuards(t *testing.T) {
	tenant, key := uuid.NewString(), uuid.NewString()
	const identifier = "org/demo:2.0.1@0123456789abcdef0123456789abcdef"
	ids := map[string]string{"org/demo": identifier}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, change := range []string{"tenant", "package", "id", "leftover", ""} {
		row := domain.Object{"id": key, "tenant_id": tenant, "plugin_id": "org/demo", "plugin_unique_identifier": identifier}
		d := migrationCleanup{tenant: tenant, key: key, rows: []domain.Object{row}}
		switch change {
		case "tenant":
			row["tenant_id"] = uuid.NewString()
		case "package":
			row["plugin_unique_identifier"] = "org/demo:2.0.2@0123456789abcdef0123456789abcdef"
		case "id":
			row["id"] = ""
		case "leftover":
			d.leftover = true
		}
		s := Service{Daemon: &d}
		err := s.releaseMigration(ctx, tenant, ids)
		if (err == nil) != (change == "") || (d.calls == 1) != (change == "" || change == "leftover") {
			t.Fatal(change, d.calls, err)
		}
	}
}
