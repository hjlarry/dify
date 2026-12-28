package workflow_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

const approvalGraph = `{"nodes":[
 {"id":"s","data":{"type":"start","variables":[{"variable":"text","type":"text-input","required":true}]}},
 {"id":"r","data":{"type":"human-input","title":"审核","form_content":"{{#s.text#}} {{#$output.note#}}",
 "delivery_methods":[{"type":"webapp"},{"type":"email","config":{"subject":"审核","body":"{{#s.text#}} {{#url#}}","debug_mode":true,"recipients":{"items":[{"type":"external","email":"a@example.org"},{"type":"external","email":"a@example.org"}]}}}],
 "inputs":[{"type":"paragraph","output_variable_name":"note","default":{"type":"variable","selector":["s","text"]}}],
 "user_actions":[{"id":"ok","title":"批准"}]}},
 {"id":"e","data":{"type":"end","outputs":[{"variable":"answer","value_selector":["r","__rendered_content"]}]}},
 {"id":"expired","data":{"type":"end","outputs":[{"variable":"state","value_selector":["r","__action_id"]}]}}
 ],"edges":[{"source":"s","target":"r"},{"source":"r","sourceHandle":"ok","target":"e"},{"source":"r","sourceHandle":"__timeout","target":"expired"}]}`

func readFrames(t *testing.T, s *workflow.Service, o domain.RunOwner) ([]string, map[string][]engine.Fields) {
	t.Helper()
	events, err := s.Runs.Events(t.Context(), o.Principal(), o.Run, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	kinds := []string{}
	values := map[string][]engine.Fields{}
	for _, event := range events {
		var b struct{ Data engine.Fields }
		if err = json.Unmarshal(event.Body, &b); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, event.Kind)
		values[event.Kind] = append(values[event.Kind], b.Data)
	}
	return kinds, values
}
func TestHumanInputResume(t *testing.T) {
	ctx := t.Context()
	c, s := executionHost(t)
	req := runRequest(t, c, approvalGraph)
	req.Inputs = engine.Fields{"text": "private-value"}
	for _, scenario := range []string{"approve", "timeout", "tampered", "stop"} {
		t.Run(scenario, func(t *testing.T) {
			e, err := s.Submit(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			o := e.Owner
			row := executeJob(t, s, e)
			if row.Status != "paused" || row.Finished != nil {
				t.Fatal(row.Status, row.Error)
			}
			kinds, data := readFrames(t, s, o)
			if len(kinds) < 2 || !slices.Equal(kinds[len(kinds)-2:], []string{"human_input_required", "workflow_paused"}) {
				t.Fatal(kinds)
			}
			ask := data["human_input_required"][0]
			if ask["form_content"] != "private-value {{#$output.note#}}" || ask["display_in_ui"] != true || ask["resolved_default_values"].(engine.Fields)["note"] != "private-value" {
				t.Fatal(ask)
			}
			token := ask["form_token"].(string)
			paused := data["workflow_paused"][0]
			reason := paused["reasons"].([]any)[0].(engine.Fields)
			if reason["TYPE"] != "human_input_required" || reason["form_token"] != token || reason["display_in_ui"] != nil || paused["status"] != "paused" {
				t.Fatal(reason)
			}
			f, err := s.Runs.ExecutionForm(ctx, o, ask["form_id"].(string), "r")
			if err != nil || len(f.Recipients) != 3 {
				t.Fatal(err, len(f.Recipients))
			}
			for _, r := range f.Recipients {
				if r.Kind != "standalone_web_app" {
					if _, _, err = s.FormService().Active(ctx, o.Principal(), "service-api", r.Token); !errors.Is(err, domain.ErrNoForm) {
						t.Fatal("internal recipient surfaced", err)
					}
				}
			}
			bad := o.Principal()
			bad.App = uuid.NewString()
			if _, _, err = s.FormService().Active(ctx, bad, "service-api", token); !errors.Is(err, domain.ErrNoForm) {
				t.Fatal("cross application form", err)
			}
			var key string
			if err = c.Storage.PG.QueryRow(ctx, "SELECT state_object_key FROM workflow_pauses WHERE workflow_run_id=$1 AND resumed_at IS NULL", o.Run).Scan(&key); err != nil {
				t.Fatal(err)
			}
			objects := s.FormService().Objects
			content, err := objects.Read(ctx, key, 1<<20)
			if err != nil || len(content) < 100 || bytes.Contains(content, []byte("private-value")) {
				t.Fatal("unprotected checkpoint", err)
			}
			switch scenario {
			case "timeout":
				pgtest.Exec(t, c.Storage.PG, "UPDATE human_input_forms SET expiration_time=now()-interval '1 minute' WHERE id=$1", f.ID)
				if ok, err := s.FormService().Expire(ctx); err != nil || !ok {
					t.Fatal(ok, err)
				}
			case "stop":
				if err = s.Runs.Stop(ctx, o.Principal(), e.Task); err != nil {
					t.Fatal(err)
				}
			default:
				if scenario == "tampered" {
					if err = objects.Replace(ctx, key, []byte(`{"version":"1"}`)); err != nil {
						t.Fatal(err)
					}
				}
				if err = s.SubmitForm(ctx, o.Principal(), "service-api", token, "ok", nil); !errors.Is(err, domain.ErrFormData) {
					t.Fatal(err)
				}
				if err = s.SubmitForm(ctx, o.Principal(), "service-api", token, "ok", engine.Fields{"note": "提交"}); err != nil {
					t.Fatal(err)
				}
				if err = s.SubmitForm(ctx, o.Principal(), "service-api", token, "ok", engine.Fields{"note": "other"}); !errors.Is(err, domain.ErrFormSubmitted) {
					t.Fatal(err)
				}
			}
			row = executeJob(t, s, e)
			kinds, data = readFrames(t, s, o)
			if _, err = objects.Read(ctx, key, 1<<20); err == nil {
				t.Fatal("old pause still live")
			}
			if kinds[len(kinds)-1] != "workflow_finished" {
				t.Fatal(kinds)
			}
			switch scenario {
			case "approve":
				if row.Status != "succeeded" || !strings.Contains(string(row.Outputs), "private-value 提交") {
					t.Fatal(row.Status, row.Error, string(row.Outputs), kinds)
				}
				i := slices.Index(kinds, "human_input_form_filled")
				if i < 0 || kinds[i+1] != "node_finished" || data[kinds[i]][0]["action_text"] != "批准" {
					t.Fatal(kinds)
				}

			case "timeout":
				if row.Status != "succeeded" || !slices.Contains(kinds, "human_input_form_timeout") || !strings.Contains(string(row.Outputs), `"state":""`) {
					t.Fatal(row.Status, row.Error, string(row.Outputs), kinds)
				}
			case "tampered":
				if row.Status != "failed" || row.Error != domain.ErrPause.Error() {
					t.Fatal(row.Status, row.Error)
				}
			case "stop":
				if row.Status != "stopped" {
					t.Fatal(row.Status, row.Error)
				}
			}
		})
	}
}

func TestFormSurfaceEvents(t *testing.T) {
	delivery := domain.PendingForm{Record: domain.FormRecord{Recipients: []domain.Recipient{{Token: "private", Kind: "backstage"}, {Token: "public", Kind: "standalone_web_app"}}}}
	for origin, token := range map[string]string{"debugger": "private", "explore": "private", "service-api": "public", "openapi": "public", "web-app": "public", "trigger": ""} {
		j := domain.Job{Execution: domain.Execution{Origin: origin}}
		events, err := usecase.PauseFrames(j, domain.Run{}, []domain.PendingForm{delivery})
		if err != nil || len(events) != 2 {
			t.Fatal(err)
		}
		for _, e := range events {
			if bytes.Contains(e.Body, []byte("private")) != (token == "private") || bytes.Contains(e.Body, []byte("public")) != (token == "public") {
				t.Fatal(origin, string(e.Body))
			}
		}
	}
}

func TestFreshWorkerParallelForms(t *testing.T) {
	ctx := t.Context()
	c, s := executionHost(t)
	graph := `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"a","data":{"type":"human-input","title":"A","delivery_methods":[{"type":"webapp"}],"user_actions":[{"id":"ok","title":"Pass"}]}},{"id":"b","data":{"type":"human-input","title":"B","delivery_methods":[{"type":"webapp"}],"user_actions":[{"id":"ok","title":"确认"}]}},{"id":"e","data":{"type":"end","outputs":[{"variable":"a","value_selector":["a","__action_value"]},{"variable":"b","value_selector":["b","__action_value"]}]}}],"edges":[{"source":"s","target":"a"},{"source":"s","target":"b"},{"source":"a","sourceHandle":"ok","target":"e"},{"source":"b","sourceHandle":"ok","target":"e"}]}`
	e, err := s.Submit(ctx, runRequest(t, c, graph))
	if err != nil {
		t.Fatal(err)
	}
	if row := executeJob(t, s, e); row.Status != "paused" {
		t.Fatal(row.Status, row.Error)
	}
	_, data := readFrames(t, s, e.Owner)
	asks := data["human_input_required"]
	if len(asks) != 2 {
		t.Fatal(len(asks))
	}
	var key string
	if err = c.Storage.PG.QueryRow(ctx, "SELECT state_object_key FROM workflow_pauses WHERE workflow_run_id=$1", e.Owner.Run).Scan(&key); err != nil {
		t.Fatal(err)
	}
	for i, ask := range asks {
		if err = s.SubmitForm(ctx, e.Owner.Principal(), "service-api", ask["form_token"].(string), "ok", engine.Fields{}); err != nil {
			t.Fatal(err)
		}
		row := executeJob(t, s, e)
		kinds, data := readFrames(t, s, e.Owner)
		if i == 0 {
			if row.Status != "paused" || len(data["human_input_required"]) != 3 || data["human_input_required"][2]["form_token"] != asks[1]["form_token"] {
				t.Fatal(row.Status, row.Error, kinds)
			}
			if _, err = s.FormService().Objects.Read(ctx, key, 1<<20); err == nil {
				t.Fatal("stale pause")
			}
		} else {
			if row.Status != "succeeded" || len(data["human_input_form_filled"]) != 2 || len(data["workflow_finished"]) != 1 || string(row.Outputs) != `{"a":"Pass","b":"确认"}` {
				t.Fatal(row.Status, row.Error, kinds, string(row.Outputs))
			}
		}
	}
}

type unavailablePauses struct{ blob.Store }

func (unavailablePauses) Create(context.Context, string, []byte) error {
	return errors.New("storage offline")
}

func TestHumanInputStorageRetry(t *testing.T) {
	ctx := t.Context()
	c, s := executionHost(t)
	req := runRequest(t, c, approvalGraph)
	req.Inputs = engine.Fields{"text": "pause"}
	e, err := s.Submit(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	retry := *s
	retry.Forms = s.FormService()
	retry.Forms.Objects = unavailablePauses{retry.Forms.Objects}
	if ok, err := retry.Worker().RunOnce(ctx, e.Owner.Run); !ok || err == nil || err.Error() != "storage offline" {
		t.Fatal(ok, err)
	}
	kinds, events := readFrames(t, s, e.Owner)
	for _, start := range events["node_started"] {
		if start["node_id"] == "r" {
			t.Fatal("uncommitted form exposed", kinds)
		}
	}
	if len(events["human_input_required"]) != 0 {
		t.Fatal(kinds)
	}
	pgtest.Exec(t, c.Storage.PG, "UPDATE go_workflow_jobs SET available_at=now()-interval '1 second' WHERE run_id=$1", e.Owner.Run)
	row := executeJob(t, s, e)
	kinds, events = readFrames(t, s, e.Owner)
	if row.Status != "paused" || len(events["human_input_required"]) != 1 || len(events["node_started"]) != 2 || len(events["workflow_started"]) != 1 {
		t.Fatal(row.Status, row.Error, kinds)
	}
	var count int
	if err = c.Storage.PG.QueryRow(ctx, "SELECT count(*) FROM human_input_forms WHERE workflow_run_id=$1", e.Owner.Run).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

type sendFormMessage func(context.Context, string, string, string, string) error

func (f sendFormMessage) Send(ctx context.Context, id, to, subject, html string) error {
	return f(ctx, id, to, subject, html)
}

func TestFormDelivery(t *testing.T) {
	c, s := executionHost(t)
	ctx := t.Context()
	graph := strings.Replace(approvalGraph, `"审核","body":"{{#s.text#}} {{#url#}}"`, `"<b>审批</b>\r\n通知","body":"**{{#s.text#}}** [点击]({{#url#}}) ![pixel](https://example.org/track) [bad](javascript:bad) <script>no</script>"`, 1)
	req := runRequest(t, c, graph)
	req.Inputs = engine.Fields{"text": "确认"}
	s.Forms = s.FormService()
	s.Forms.WebURL = "https://demo.example.org/"
	messages := make(chan []string, 20)
	s.Forms.Mail = sendFormMessage(func(ctx context.Context, id, to, subject, html string) error {
		messages <- []string{id, to, subject, html}
		return errors.New("mailbox temporarily offline")
	})
	run := func() domain.Execution {
		t.Helper()
		e, err := s.Submit(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if row := executeJob(t, s, e); row.Status != "paused" {
			t.Fatal(row.Status, row.Error)
		}
		return e
	}
	e := run()
	_, data := readFrames(t, s, e.Owner)
	f, err := s.Runs.ExecutionForm(ctx, e.Owner, data["human_input_required"][0]["form_id"].(string), "r")
	if err != nil {
		t.Fatal(err)
	}
	var mail domain.Recipient
	for _, r := range f.Recipients {
		if r.Kind == "email_external" {
			mail = r
		}
	}
	if ok, err := s.Forms.Deliver(ctx); err == nil || !ok {
		t.Fatal(ok, err)
	}
	if len(messages) != 1 {
		t.Fatal(len(messages))
	}
	sent := <-messages
	if sent[0] != mail.ID || sent[1] != "a@example.org" || sent[2] != "审批 通知" || !strings.Contains(sent[3], "<strong>确认</strong>") || !strings.Contains(sent[3], `href="https://demo.example.org/form/`+mail.Token+`"`) || strings.Contains(sent[3], "javascript:") || strings.Contains(sent[3], "<script") || strings.Contains(sent[3], "track") {
		t.Fatal("mail payload", sent[1:])
	}
	if ok, err := s.Forms.Deliver(ctx); err != nil || ok {
		t.Fatal(ok, err)
	}
	s.Forms.Mail = sendFormMessage(func(ctx context.Context, id, to, subject, html string) error {
		messages <- []string{id, to, subject, html}
		return nil
	})
	pgtest.Exec(t, c.Storage.PG, "UPDATE go_workflow_form_mail SET available_at=now() WHERE recipient_id=$1", mail.ID)
	results := make(chan bool, 10)
	for range cap(results) {
		go func() {
			claimed, err := s.Forms.Deliver(ctx)
			if err != nil {
				t.Error(err)
			}
			results <- claimed
		}()
	}
	count := 0
	for range cap(results) {
		if <-results {
			count++
		}
	}
	if count != 1 || len(messages) != 1 || !slices.Equal(sent, <-messages) {
		t.Fatal(count)
	}
	second := run()
	_, data = readFrames(t, s, second.Owner)
	token := data["human_input_required"][0]["form_token"].(string)
	if err = s.SubmitForm(ctx, second.Owner.Principal(), "service-api", token, "ok", engine.Fields{"note": "done"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.Forms.Deliver(ctx); err != nil || !ok || len(messages) != 0 {
		t.Fatal(ok, err)
	}
	if ok, err := s.Forms.Deliver(ctx); err != nil || ok {
		t.Fatal(ok, err)
	}
}
