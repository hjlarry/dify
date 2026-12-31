package conversation_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
)

func openJobHost(t *testing.T, graph string) *host {
	h := newHost(t, graph)
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	h.s.Jobs.Cache, h.s.Jobs.TTL = client, 24*time.Hour
	h.req.Origin = "openapi"
	return h
}

func TestChatflowJobView(t *testing.T) {
	ctx := t.Context()
	h := openJobHost(t, greeting)
	s, r := h.s, h.req
	job, ok, err := s.BeginJob(ctx, r.Caller, "run.console_app.advanced_chat", "once", "")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	r.JobRun = job.RunID()
	turn, err := s.Chatflow(ctx, r)
	if err != nil || turn.Run != r.JobRun {
		t.Fatal(turn.Run, err)
	}
	if err = job.Attach(ctx, turn.Task, turn.Message, turn.Conversation, false); err != nil {
		t.Fatal(err)
	}
	v, err := job.Wait(ctx, time.Now(), false, nil)
	if err != nil || v.Status != "running" || v.Run != turn.Run || *v.Message != turn.Message || v.Answer != nil {
		t.Fatal(v, err)
	}
	other := r.Principal
	other.User = uuid.NewString()
	if _, err = s.FindJob(ctx, other, v.ID); !errors.Is(err, domain.ErrOpenJob) {
		t.Fatal("other caller", err)
	}
	if res := h.run(turn); res.Status != "succeeded" {
		t.Fatal(res.Error)
	}
	retry, won, err := s.BeginJob(ctx, r.Caller, "get.run.event", "once", uuid.NewString())
	if err != nil || won || retry.RunID() != turn.Run {
		t.Fatal(won, err)
	}
	final, err := retry.Wait(ctx, time.Now(), true, nil)
	if err != nil || final.Status != "succeeded" || final.Op != v.Op || *final.Answer != "小王，你好（1）" || *final.Conversation != turn.Conversation {
		t.Fatal(final, err)
	}
	row, err := s.Jobs.Get(ctx, r.Principal, v.ID)
	if err != nil || row.Stop || row.Ending == nil || row.Ending.Status != "succeeded" {
		t.Fatal("terminal job stop", err)
	}
	h.chatRule(sensitive)
	r.Query = "拦截"
	preset, _, err := s.BeginJob(ctx, r.Caller, v.Op, "", "")
	if err != nil {
		t.Fatal(err)
	}
	r.JobRun = preset.RunID()
	turn, err = s.Chatflow(ctx, r)
	if err != nil || turn.Preset == "" || turn.Run != "" {
		t.Fatal("needed preset", err)
	}
	if err = preset.Attach(ctx, turn.Task, turn.Message, turn.Conversation, true); err != nil {
		t.Fatal(err)
	}
	final, err = preset.Wait(ctx, time.Now(), false, nil)
	if err != nil || final.Status != "succeeded" || final.Answer == nil || *final.Answer != turn.Preset {
		t.Fatal("moderation result", final, err)
	}
}

func TestChatflowJobLifetime(t *testing.T) {
	h := openJobHost(t, greeting)
	s, r := h.s, h.req
	ctx := t.Context()
	job, _, err := s.BeginJob(ctx, r.Caller, "run.console_app.advanced_chat", "late", "")
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = job.Wait(canceled, time.Now().Add(time.Hour), false, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
	v, err := job.Wait(ctx, time.Now(), true, nil)
	if err != nil || v.Status != "running" {
		t.Fatal(v, err)
	}
	r.JobRun = job.RunID()
	turn, err := s.Chatflow(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = job.Wait(ctx, time.Now(), false, func(string) {}); err != nil {
		t.Fatal(err)
	}
	if run := h.run(turn); run.Status != "stopped" {
		t.Fatal("lost early stop", run.Status)
	}
	stale, _, err := s.BeginJob(ctx, r.Caller, v.Op, "stale", "")
	if err != nil {
		t.Fatal(err)
	}
	r.JobRun = stale.RunID()
	turn, err = s.Chatflow(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	h.exec("UPDATE workflow_runs SET created_at=now()-interval '3 hours' WHERE id=$1", turn.Run)
	v, err = stale.Wait(ctx, time.Now(), false, nil)
	if err != nil || v.Status != "failed" || v.Error == nil || !strings.Contains(*v.Error, "time limit") {
		t.Fatal("stall", v, err)
	}
	if run := h.run(turn); run.Status != "succeeded" {
		t.Fatal(run.Error)
	}
	v, err = stale.Wait(ctx, time.Now(), false, nil)
	if err != nil || v.Status != "failed" {
		t.Fatal("job changed after reported failure", v, err)
	}
}

func TestChatflowJobPause(t *testing.T) {
	h := openJobHost(t, approval)
	s, r := h.s, h.req
	r.Inputs = obj{}
	ctx := t.Context()
	job, _, err := s.BeginJob(ctx, r.Caller, "run.console_app.advanced_chat", "", "")
	if err != nil {
		t.Fatal(err)
	}
	r.JobRun = job.RunID()
	turn, err := s.Chatflow(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if status := h.run(turn).Status; status != "paused" {
		t.Fatal(status)
	}
	v, err := job.Wait(ctx, time.Now().Add(10*time.Second), false, nil)
	if err != nil || v.Status != "paused" || v.Form == nil || v.Draft {
		t.Fatal(v, err)
	}
	if ttl, err := s.Jobs.Cache.TTL(ctx, "run_job:"+r.Tenant+":"+v.ID).Result(); err != nil || ttl < 6*24*time.Hour {
		t.Fatal(ttl, err)
	}
	h.exec("UPDATE workflow_runs SET created_at=now()-interval '3 hours' WHERE id=$1", turn.Run)
	h.approve(turn)
	v, err = job.Wait(ctx, time.Now(), false, nil)
	if err != nil || v.Form != nil || v.Status == "failed" {
		t.Fatal("resumed phase treated as stalled", v, err)
	}
	if status := h.run(turn).Status; status != "succeeded" {
		t.Fatal(status)
	}
	v, err = job.Wait(ctx, time.Now(), false, nil)
	if err != nil || v.Status != "succeeded" || v.Answer == nil || *v.Answer != "前：你好。后：同意。" {
		t.Fatal(v, err)
	}
}
