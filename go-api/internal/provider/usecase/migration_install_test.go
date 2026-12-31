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
