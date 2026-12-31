package repo_test

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestPluginUpgradeReservations(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := repo.Store{Pool: db}
	anchor := time.Now().UTC().Truncate(24 * time.Hour).Add(24*time.Hour + 15*time.Minute)
	has := func(at time.Time, want bool) {
		t.Helper()
		yes, err := s.HasPluginUpgrades(ctx, at)
		if err != nil || yes != want {
			t.Fatal(at, yes, err)
		}
	}
	configure := func(sec int32, setting, status string) string {
		t.Helper()
		id := uuid.NewString()
		pgtest.Exec(t, db, "INSERT INTO tenants(id,name,status) VALUES($1,'workspace',$2)", id, status)
		u := domain.UpgradeSettings{Setting: setting, Time: sec, Mode: "exclude", Include: []string{}, Exclude: []string{"org/kept"}}
		if err := s.SavePluginAutoUpgrade(ctx, id, "model", u); err != nil {
			t.Fatal(err)
		}
		return id
	}
	for _, sec := range []int32{-1, 869, 1770, 86400} {
		configure(sec, "latest", "normal")
	}
	configure(900, "disabled", "normal")
	configure(900, "latest", "archive")
	has(anchor, false)
	configure(870, "latest", "normal")
	has(anchor, true)
	has(anchor.Add(time.Millisecond), true) // includes the plugin scheduled at 1770
	for range 40 {
		configure(1769, "fix_only", "normal")
	}
	var wg sync.WaitGroup
	counts := make(chan int64, 8)
	for range cap(counts) {
		wg.Go(func() {
			n, err := s.SchedulePluginUpgrades(ctx, anchor.In(time.FixedZone("test", -8*3600)))
			if err != nil {
				t.Error(err)
			}
			counts <- n
		})
	}
	wg.Wait()
	close(counts)
	var total int64
	for n := range counts {
		total += n
	}
	if total != 41 {
		t.Fatal(total)
	}
	var first, second, last int
	if err := db.QueryRow(ctx, `SELECT count(*) FILTER(WHERE available_at=$1),count(*) FILTER(WHERE available_at=$1::timestamptz+interval '5 minutes'),count(*) FILTER(WHERE available_at=$1::timestamptz+interval '10 minutes')
      FROM go_plugin_upgrades WHERE deadline=$1::timestamptz+interval '3 hours' AND logical_day=($1::timestamptz AT TIME ZONE 'UTC')::date`, anchor).Scan(&first, &second, &last); err != nil || first != 20 || second != 20 || last != 1 {
		t.Fatal(first, second, last, err)
	}
	none := func() {
		t.Helper()
		if j, err := s.ClaimPluginUpgrade(ctx); err != nil || j != nil {
			t.Fatal(j, err)
		}
	}
	none()
	pgtest.Exec(t, db, "UPDATE tenant_plugin_auto_upgrade_strategies SET strategy_setting='disabled'")
	pgtest.Exec(t, db, "UPDATE go_plugin_upgrades SET available_at=now()")
	jobs := make(chan *domain.PluginUpgrade, 48)
	for range cap(jobs) {
		wg.Go(func() {
			j, err := s.ClaimPluginUpgrade(ctx)
			if err != nil {
				t.Error(err)
			} else if j != nil {
				jobs <- j
			}
		})
	}
	wg.Wait()
	if len(jobs) != 20 {
		t.Fatal(len(jobs))
	}
	close(jobs)
	seen := map[string]bool{}
	for j := range jobs {
		if j.Category != "model" || seen[j.Tenant] || !j.Settings.Valid() || j.Settings.Setting == "disabled" || len(j.Settings.Exclude) != 1 || j.Settings.Exclude[0] != "org/kept" {
			t.Fatal(j)
		}
		seen[j.Tenant] = true
		if len(seen) != 1 {
			continue
		}
		none()
		pgtest.Exec(t, db, "UPDATE go_plugin_upgrades SET available_at=now()-interval '5 minutes' WHERE lease=$1", j.Lease)
		next, err := s.ClaimPluginUpgrade(ctx)
		if err != nil || next == nil || next.Tenant != j.Tenant || next.Lease == j.Lease {
			t.Fatal(next, err)
		}
		if err := s.FinishPluginUpgrade(ctx, *j); err == nil {
			t.Fatal("stale worker acknowledged successor")
		}
		none()
		if err := s.FinishPluginUpgrade(ctx, *next); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishPluginUpgrade(ctx, *next); err == nil {
			t.Fatal("duplicate finish")
		}
	}
	pgtest.Exec(t, db, "UPDATE go_plugin_upgrades SET deadline=now()-interval '1 second'")
	none()
	has(anchor, false)
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM go_plugin_upgrades").Scan(&n); err != nil || n != 19 {
		t.Fatal(n, err)
	}
	pgtest.Exec(t, db, "UPDATE go_plugin_upgrades SET available_at=now()")
	has(anchor, false)
	if err := db.QueryRow(ctx, "SELECT count(*) FROM go_plugin_upgrades").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestPluginUpgradeMidnight(t *testing.T) {
	db := pgtest.Open(t)
	s := repo.Store{Pool: db}
	ctx := t.Context()
	day := time.Now().UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	id := uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name) VALUES($1,'workspace')", id)
	configure := func(sec int32) {
		t.Helper()
		u := domain.AbsentUpgrade(id)
		u.Setting = "latest"
		u.Time = sec
		if err := s.SavePluginAutoUpgrade(ctx, id, "tool", u); err != nil {
			t.Fatal(err)
		}
	}
	queue := func(at time.Time, want int64) {
		t.Helper()
		if n, err := s.SchedulePluginUpgrades(ctx, at); err != nil || n != want {
			t.Fatal(at, n, err)
		}
	}
	configure(86399)
	queue(day, 0)
	configure(870)
	queue(day, 0)
	queue(day.Add(time.Millisecond), 1)
	configure(0)
	queue(day, 0)
	queue(day.Add(24*time.Hour), 1)
	pgtest.Exec(t, db, "UPDATE go_plugin_upgrades SET available_at=now()")
	a, err := s.ClaimPluginUpgrade(ctx)
	if err != nil || a == nil {
		t.Fatal(err, a)
	}
	if b, err := s.ClaimPluginUpgrade(ctx); err != nil || b != nil {
		t.Fatal("same category already running", err, b)
	}
	if err := s.FinishPluginUpgrade(ctx, *a); err != nil {
		t.Fatal(err)
	}
	b, err := s.ClaimPluginUpgrade(ctx)
	if err != nil || b == nil || b.Lease == a.Lease {
		t.Fatal(err, b)
	}
	pgtest.Exec(t, db, "DELETE FROM tenants WHERE id=$1", id)
	if err := s.FinishPluginUpgrade(ctx, *b); err == nil {
		t.Fatal("deleted workspace acknowledged")
	}
}
