package transport

import (
	"context"
	"net/http"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type parentOperation struct {
	Capability    string              `json:"capability"`
	Run           string              `json:"run_id"`
	Action        string              `json:"action"`
	Kind          string              `json:"target_kind"`
	Target        *string             `json:"target_id"`
	Call          *string             `json:"call_id"`
	Previous      *string             `json:"previous_call_id"`
	Key           *string             `json:"idempotency_key"`
	Input         any                 `json:"input"`
	Name          string              `json:"task_name"`
	Materials     []string            `json:"material_ids"`
	Format        string              `json:"output_format"`
	After         int32               `json:"after_sequence"`
	AfterCall     string              `json:"after_call_id"`
	AfterQuestion string              `json:"after_question_id"`
	Questions     []run.CallQuestion  `json:"seen_questions"`
	Results       []run.ResultReceipt `json:"seen_results"`
	Question      *int32              `json:"question_sequence"`
	Unavailable   bool                `json:"unavailable"`
	Proactive     bool                `json:"proactive"`
}

func (r parentOperation) valid() bool {
	switch r.Action {
	case "start", "continue", "query", "wait", "supplement", "stop", "pending", "try_finalize", "close":
	default:
		return false
	}
	if r.Kind != "" && r.Kind != "dify" && r.Kind != "temporary" || !run.CallFormat(r.Format) || r.Key != nil && utf8.RuneCountInString(*r.Key) > 255 || r.After < 0 || r.Question != nil && *r.Question <= 0 {
		return false
	}
	for _, q := range r.Questions {
		if q.Sequence <= 0 || q.ID == "" {
			return false
		}
	}
	for _, v := range r.Results {
		if v.ID == "" || v.Token == "" {
			return false
		}
	}
	return len(r.Capability) == 101 && len(r.Run) >= 32 && len(r.Run) <= 36 && len(r.Materials) <= 100 && len(r.Questions) <= 4096 && len(r.Results) <= 4096
}

func (a API) agentCalls(w http.ResponseWriter, req *http.Request) {
	var r parentOperation
	if !decodeAgent(w, req, &r, 64<<20) || !r.valid() {
		httpserver.WriteError(w, 400, "invalid_request", "Invalid Agent Call operation.")
		return
	}
	ctx := req.Context()
	p, err := a.Service.Workflows.OpenCalls(ctx, r.Capability, r.Run)
	if err != nil {
		httpserver.WriteError(w, 404, "not_found", "Not found.")
		return
	}
	out, err := a.operateCall(ctx, p, r)
	if err != nil {
		out = callFailure(err)
	}
	httpserver.WriteJSON(w, 200, out)
}

func (a API) operateCall(ctx context.Context, p run.CallParent, r parentOperation) (fields, error) {
	wf := a.Service.Workflows
	switch r.Action {
	case "start", "continue":
		if r.Kind == "" || r.Target == nil || r.Key == nil || (r.Action == "continue") != (r.Previous != nil) {
			return nil, run.ErrCallOperation
		}
		in := run.CallRequest{Target: run.CallTarget{Kind: r.Kind, ID: *r.Target}, Key: *r.Key, Input: r.Input, TaskName: r.Name, Materials: r.Materials, Format: r.Format}
		if r.Previous != nil {
			if *r.Previous == "" {
				return nil, run.ErrCallUUID
			}
			in.Previous = *r.Previous
		}
		receipt, err := wf.SubmitCall(ctx, p, in)
		return fields{"kind": "accepted", "call_id": receipt.ID, "context_id": callValue(receipt.Context), "target_id": in.Target.ID, "target_kind": in.Target.Kind}, err
	case "pending", "try_finalize":
		poll := run.CallPoll{Seen: r.Questions, Receipts: r.Results, AfterCall: r.AfterCall, AfterQuestion: r.AfterQuestion, Finalize: r.Action == "try_finalize"}
		if poll.Finalize {
			poll.After = r.After
		}
		inbox, err := wf.Runs.PollCalls(ctx, p, poll)
		return inboxResponse(inbox), err
	case "close":
		return fields{"kind": "closed"}, wf.Runs.CloseCallParent(ctx, p)
	}
	if r.Call == nil {
		return nil, run.CallError("call_id_required")
	}
	id := *r.Call
	switch r.Action {
	case "query":
		record, page, err := wf.Runs.QueryCall(ctx, p, id, r.After)
		return queryResponse(record, page), err
	case "wait":
		update, err := wf.Runs.WaitCall(ctx, p, id, r.After, r.Questions)
		return updateResponse(update), err
	case "supplement":
		if r.Key == nil {
			return nil, run.CallError("invalid_supplement")
		}
		post := run.CallPost{Key: *r.Key, Kind: "supplement", Payload: r.Input, Materials: r.Materials, Unavailable: r.Unavailable, Proactive: r.Proactive}
		if r.Question != nil {
			post.Question = *r.Question
		}
		if post.Unavailable && post.Payload == nil {
			post.Payload = "Parent cannot provide the requested information."
		}
		seq, err := wf.SupplementCall(ctx, p, id, post)
		return fields{"kind": "accepted", "call_id": id, "sequence": seq}, err
	case "stop":
		ids, err := wf.Runs.RequestCallStop(ctx, p, id, "stop_requested")
		return fields{"kind": "stop_requested", "call_ids": ids}, err
	}
	return nil, run.ErrCallOperation
}
