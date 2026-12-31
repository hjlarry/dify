package acceptance_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestRepairSitesCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	tenant, removed, empty, owner, member := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tenants(id,name) VALUES($1,'Ready'),($2,'Empty')`, tenant, empty)
	pgtest.Exec(t, db, `INSERT INTO accounts(id,name,email,status,interface_language) VALUES($1,'Member','member@example.org','active','de-DE'),($2,'Owner','owner@example.org','active','zh-Hans')`, member, owner)
	pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role,created_at) VALUES($1,$2,'normal','2020-01-01'),($1,$3,'owner','2021-01-01')`, tenant, member, owner)
	// A full first page cannot be repaired, even on the next invocation.
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api)
 SELECT lpad(to_hex(i),32,'0')::uuid,$1,'Orphan','chat',true,true FROM generate_series(1,1001) i`, removed)
	public, private := "eeeeeeee-0000-4000-8000-000000000001", uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,created_by,updated_by,icon_type,icon,icon_background) VALUES
 ($1,$2,'Existing','agent',true,true,$3,$4,'emoji','A','#fff'),($5,$2,'Runtime','agent',false,false,NULL,NULL,NULL,NULL,NULL),
 (gen_random_uuid(),$2,'Unsupported','completion',true,true,NULL,NULL,NULL,NULL,NULL),
 (gen_random_uuid(),$6,'Empty','workflow',true,true,NULL,NULL,NULL,NULL,NULL)`, public, tenant, removed, member, private, empty)
	pgtest.Exec(t, db, `INSERT INTO agents(tenant_id,name,description,role,scope,source,app_id,backing_app_id) VALUES($1,'Test','','','roster','agent_app',$2,$3)`, tenant, public, private)
	const command = "fix-app-site-missing"
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	makeCmd := func() *exec.Cmd {
		cmd := exec.CommandContext(ctx, filepath.Join(d.dir, "worker"), command)
		cmd.Dir, cmd.Env = d.dir, d.env
		return cmd
	}
	a, b := makeCmd(), makeCmd()
	if err := a.Start(); err != nil {
		t.Fatal(err)
	}
	out, err := b.CombinedOutput()
	if aerr := a.Wait(); err != nil || aerr != nil {
		t.Fatal(aerr, err, string(out))
	}
	var n int
	var ok bool
	if err := db.QueryRow(ctx, `SELECT count(*),bool_and(app_id=$1 AND title='Existing' AND icon_type='emoji' AND icon='A' AND icon_background='#fff' AND default_language='zh-Hans' AND customize_token_strategy='not_allow' AND length(code)=16 AND created_by=$2 AND updated_by=$3) FROM sites`, public, removed, member).Scan(&n, &ok); err != nil || n != 1 || !ok {
		t.Fatal(n, ok, err)
	}
	pgtest.Exec(t, db, "UPDATE accounts SET interface_language='bad' WHERE id=$1", owner)
	pgtest.Exec(t, db, `INSERT INTO apps(tenant_id,name,mode,enable_site,enable_api) VALUES($1,'New','workflow',true,true)`, tenant)
	if out := d.run("worker", command); !strings.Contains(out, `"created":1`) || !strings.Contains(out, `"skipped":1002`) {
		t.Fatal(out)
	}
	if out := d.run("worker", command); !strings.Contains(out, `"created":0`) {
		t.Fatal(out)
	}
	if err := db.QueryRow(ctx, `SELECT count(*),count(DISTINCT code)=2 AND count(*) FILTER(WHERE default_language='en-US' AND title='New')=1 AND count(*) FILTER(WHERE default_language='zh-Hans' AND title='Existing')=1 FROM sites`).Scan(&n, &ok); err != nil || n != 2 || !ok {
		t.Fatal(n, ok, err)
	}
}

func TestConvertAgentAppsCommand(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	ctx := t.Context()
	tenant := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site,app_model_config_id)
 SELECT md5(n::text)::uuid,$1,'match-'||n,'chat',true,true,md5('m'||n)::uuid FROM generate_series(1,1001) n`, tenant)
	pgtest.Exec(t, db, `INSERT INTO app_model_configs(id,app_id,agent_mode)
 SELECT app_model_config_id,id,CASE WHEN name='match-1' THEN '{"max_iteration": 3, "strategy": "react"}'
 ELSE '{"enabled": true, "strategy": "function_call"}' END FROM apps`)
	for _, tc := range []struct{ mode, config string }{
		{"chat", `{"enabled":true,"strategy":"react"}`},
		{"chat", `{"strategy": "react", "enabled": true}`},
		{"chat", `{"enabled": false, "strategy": "react"}`},
		{"chat", `{"enabled": true, "strategy": "other"}`},
		{"agent", `{"enabled": true, "strategy": "react"}`},
	} {
		id, cfg := uuid.NewString(), uuid.NewString()
		pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site,app_model_config_id) VALUES($1,$2,'ignored',$3,true,true,$4)`, id, tenant, tc.mode, cfg)
		pgtest.Exec(t, db, `INSERT INTO app_model_configs(id,app_id,agent_mode) VALUES($1,$2,$3)`, cfg, id, tc.config)
	}
	// A stale pointer must not borrow another app's matching config.
	pgtest.Exec(t, db, `INSERT INTO apps(tenant_id,name,mode,enable_api,enable_site,app_model_config_id)
 SELECT tenant_id,'wrong owner','chat',true,true,app_model_config_id FROM apps WHERE name='match-1'`)
	pgtest.Exec(t, db, `INSERT INTO conversations(app_id,mode,name,inputs,status,from_source,is_deleted)
 SELECT a.id,a.mode,a.name,'{}','normal','console',idx=2 FROM apps a CROSS JOIN generate_series(1,2) idx`)
	const command = "convert-to-agent-apps"
	check := func(apps, conversations int) {
		t.Helper()
		var n, m int
		var ok bool
		if err := db.QueryRow(ctx, `SELECT count(DISTINCT a.id) FILTER(WHERE a.mode='agent-chat'), count(*) FILTER(WHERE c.mode='agent-chat'),
   bool_and(a.mode=c.mode AND (a.mode<>'agent-chat' OR a.name LIKE 'match-%'))
   FROM apps a JOIN conversations c ON c.app_id=a.id`).Scan(&n, &m, &ok); err != nil || n != apps || m != conversations || !ok {
			t.Fatal(n, m, ok, err)
		}
	}
	pgtest.Exec(t, db, "ALTER TABLE conversations ADD CONSTRAINT reject_conversion CHECK(mode<>'agent-chat')")
	cmd := exec.CommandContext(ctx, filepath.Join(d.dir, "worker"), command)
	cmd.Dir, cmd.Env = d.dir, d.env
	if err := cmd.Run(); err == nil {
		t.Fatal("conversation failure not reported")
	}
	check(0, 0)
	pgtest.Exec(t, db, "ALTER TABLE conversations DROP CONSTRAINT reject_conversion")
	if out := d.run("worker", command); !strings.Contains(out, `"apps":1001`) || !strings.Contains(out, `"conversations":2002`) {
		t.Fatal(out)
	}
	check(1001, 2002)
	if out := d.run("worker", command); !strings.Contains(out, `"apps":0`) {
		t.Fatal(out)
	}
}
