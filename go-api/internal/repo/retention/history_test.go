package retention_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/repo/retention"
)

type subscribers struct {
	protected string
	eligible  map[string]int64
	onLookup  func()
	err       error
}

func (b *subscribers) CleanupExemptions(context.Context) ([]string, error) {
	return []string{b.protected}, nil
}
func (b *subscribers) SandboxExpirations(context.Context, []string) (map[string]int64, error) {
	if b.onLookup != nil {
		fn := b.onLookup
		b.onLookup = nil
		fn()
	}
	return b.eligible, b.err
}

type fixture struct {
	t                         *testing.T
	pool                      *pgxpool.Pool
	tenant, app, conversation string
	history                   retention.History
	billing                   *subscribers
}

func setup(t *testing.T) *fixture {
	pool := pgtest.Open(t)
	c := &fixture{t: t, pool: pool, tenant: uuid.NewString(), app: uuid.NewString(), conversation: uuid.NewString()}
	c.exec("INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'sample','advanced-chat',true,true)", c.app, c.tenant)
	c.exec("INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source) VALUES($1,$2,'advanced-chat','chat','{}','normal','api')", c.conversation, c.app)
	c.billing = &subscribers{protected: uuid.NewString(), eligible: map[string]int64{c.tenant: -1}}
	p, err := commercial.NewHistoryPolicy(t.Context(), "CLOUD", c.billing, 21)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2024, 10, 1, 0, 0, 0, 0, time.UTC)
	c.history = retention.History{Pool: pool, Policy: p, Start: start, Before: start.AddDate(0, 1, 0), Batch: 3}
	return c
}
func (c *fixture) exec(sql string, args ...any) {
	c.t.Helper()
	pgtest.Exec(c.t, c.pool, sql, args...)
}
func (c *fixture) count(n int, table, cond string, args ...any) {
	c.t.Helper()
	var got int
	if err := c.pool.QueryRow(c.t.Context(), "SELECT count(*) FROM "+table+" WHERE "+cond, args...).Scan(&got); err != nil || got != n {
		c.t.Fatal(table, cond, got, n, err)
	}
}
func (c *fixture) run(status string, at time.Time) string {
	c.t.Helper()
	id := uuid.NewString()
	c.exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at)
 VALUES($1,$2,$3,gen_random_uuid(),'chatflow','app-run','1',$4,'account',gen_random_uuid(),$5)`, id, c.tenant, c.app, status, at)
	return id
}
func (c *fixture) message(at time.Time, run any) string {
	c.t.Helper()
	id := uuid.NewString()
	c.exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,workflow_run_id)
 VALUES($1,$2,$3,'{}','test','{}',0,'hello',0,'USD','api',$4,$5)`, id, c.app, c.conversation, at, run)
	return id
}
