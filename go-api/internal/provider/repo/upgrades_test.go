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

func TestPluginUpgradeBackfill(t *testing.T) {
	ctx := t.Context()
	s := repo.Store{Pool: pgtest.Open(t)}
	a, b := "11111111-0000-4000-8000-000000000001", "22222222-0000-4000-8000-000000000002"
	old := domain.UpgradeSettings{Setting: "fix_only", Mode: "exclude", Exclude: []string{}, Include: []string{}}
	save := func(id, category string, u domain.UpgradeSettings) {
		t.Helper()
		if err := s.SavePluginAutoUpgrade(ctx, id, category, u); err != nil {
			t.Fatal(err)
		}
	}
	read := func(id string) domain.UpgradePolicies {
		t.Helper()
		p, err := s.UpgradePolicies(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	count := func(limit int32, want int64) {
		t.Helper()
		n, err := s.CountUpgradeCandidates(ctx, limit)
		if err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	save(a, "tool", old)
	custom := domain.UpgradeSettings{Setting: "disabled", Mode: "partial", Time: 1337, Include: []string{"a", "b", "a", "x"}, Exclude: []string{"b", "unknown", "a"}}
	save(b, "model", old)
	save(b, "tool", custom)
	count(-1, 2)
	count(1, 1)
	count(0, 0)
	if page, err := s.UpgradeCandidates(ctx, a, 10); err != nil || len(page) != 1 || page[0] != b {
		t.Fatal(page, err)
	}
	if n, err := s.BackfillUpgrades(ctx, a, read(a), nil); err != nil || n != 5 {
		t.Fatal(n, err)
	}
	count(-1, 1)
	for _, p := range read(a) {
		setting := "fix_only"
		if p.Category == "model" {
			setting = "latest"
		}
		if p.Setting != setting || p.Time != domain.DefaultUpgradeTime(a) || p.Mode != "exclude" {
			t.Fatal(p)
		}
	}
	policies := read(b)
	if !policies.NeedsCatalog() {
		t.Fatal("tool policy not selected")
	}
	if _, err := s.BackfillUpgrades(ctx, b, policies, nil); err == nil {
		t.Fatal("ignored missing catalog")
	}
	installed := map[string]string{"a": "model", "b": "tool"}
	changed := old
	changed.Time = 5555
	save(b, "model", changed)
	if _, err := s.BackfillUpgrades(ctx, b, policies, installed); err == nil || len(read(b)) != 2 {
		t.Fatal("lost a concurrent change", err)
	}
	pgtest.Exec(t, s.Pool, "ALTER TABLE tenant_plugin_auto_upgrade_strategies ADD CONSTRAINT reject_trigger CHECK(tenant_id<>'"+b+"' OR category<>'trigger')")
	if _, err := s.BackfillUpgrades(ctx, b, read(b), installed); err == nil || len(read(b)) != 2 {
		t.Fatal("partial tenant", err)
	}
	pgtest.Exec(t, s.Pool, "ALTER TABLE tenant_plugin_auto_upgrade_strategies DROP CONSTRAINT reject_trigger")
	if n, err := s.BackfillUpgrades(ctx, b, read(b), installed); err != nil || n != 4 {
		t.Fatal(n, err)
	}
	count(-1, 0)
	for _, p := range read(b) {
		switch p.Category {
		case "model":
			if p.Setting != "fix_only" || p.Time != 5555 || p.Mode != "exclude" || len(p.Include) != 2 || p.Include[0] != "a" || p.Include[1] != "a" || len(p.Exclude) != 1 || p.Exclude[0] != "a" {
				t.Fatal(p)
			}
		case "tool":
			if len(p.Include) != 1 || p.Include[0] != "b" || len(p.Exclude) != 1 || p.Exclude[0] != "b" {
				t.Fatal(p)
			}
		default:
			if p.Setting != "disabled" || p.Mode != "partial" || p.Time != 1337 || len(p.Include) != 0 || len(p.Exclude) != 0 {
				t.Fatal(p)
			}
		}
	}
	if n, err := s.BackfillUpgrades(ctx, a, read(a), nil); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
