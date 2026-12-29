package transport

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type childAttempt struct {
	ID    string `json:"call_id"`
	Run   string `json:"run_id"`
	Token string `json:"dispatch_token"`
}

func (op childAttempt) identity() (run.ChildIdentity, bool) {
	var r run.ChildIdentity
	for field, raw := range map[*string]string{&r.ID: op.ID, &r.Token: op.Token, &r.Run: op.Run} {
		id, err := uuid.Parse(raw)
		if err != nil {
			return r, false
		}
		*field = id.String()
	}
	return r, true
}

type childOperation struct {
	childAttempt
	Action    string  `json:"action"`
	After     int32   `json:"after_sequence"`
	Key       string  `json:"message_key"`
	Question  string  `json:"question"`
	Sequence  *int32  `json:"question_sequence"`
	Completed string  `json:"completed_work"`
	Artifacts []any   `json:"artifacts"`
	Reference *string `json:"reference"`
	Variable  *string `json:"variable_name"`
	Type      *string `json:"variable_type"`
	Index     *int    `json:"variable_index"`
}

func (op childOperation) request() (run.ChildRequest, *run.FileSlot, bool) {
	r := run.ChildRequest{Action: op.Action, After: op.After}
	id, ok := op.identity()
	if !ok {
		return r, nil, false
	}
	r.ChildIdentity = id
	if op.After < 0 || op.Sequence != nil && *op.Sequence <= 0 || utf8.RuneCountInString(op.Key) > 255 || utf8.RuneCountInString(op.Question) > 2048 ||
		len(op.Artifacts) > 100 || utf8.RuneCountInString(op.Completed) > 4096 || op.Reference != nil && utf8.RuneCountInString(*op.Reference) > 512 {
		return r, nil, false
	}
	if op.Sequence != nil {
		r.Question = *op.Sequence
	}
	var slot *run.FileSlot
	if op.Variable != nil || op.Type != nil || op.Index != nil {
		if r.Action != "publish_artifact" || op.Variable == nil || op.Type == nil || *op.Type == "array[file]" && op.Index == nil {
			return r, nil, false
		}
		slot = &run.FileSlot{Name: strings.TrimSpace(*op.Variable), Kind: *op.Type}
		if op.Index != nil {
			slot.Index = *op.Index
		}
		if !slot.Valid() {
			return r, nil, false
		}
	}
	switch op.Action {
	case "request_input":
		if op.Key == "" || strings.TrimSpace(op.Question) == "" {
			return r, nil, false
		}
		if op.Artifacts == nil {
			op.Artifacts = []any{}
		}
		payload := fields{"question": op.Question, "artifacts": op.Artifacts}
		if op.Completed != "" {
			payload["completed_work"] = op.Completed
		}
		r.Post = run.CallPost{Key: op.Key, Kind: "needs_input", Payload: payload}
	case "read", "try_finalize":
	case "expire_input":
		if op.Sequence == nil {
			return r, nil, false
		}
	case "publish_artifact":
		if op.Reference == nil {
			return r, nil, false
		}
	default:
		return r, nil, false
	}
	return r, slot, true
}

func (a API) agentChild(w http.ResponseWriter, req *http.Request) {
	var op childOperation
	if !agentPayload(w, req, &op) {
		return
	}
	r, slot, ok := op.request()
	if !ok {
		httpserver.WriteError(w, 400, "invalid_request", "Invalid Native child operation.")
		return
	}
	ctx := req.Context()
	wf := a.Service.Workflows
	box, err := wf.Runs.ChildMailbox(ctx, r)
	if errors.Is(err, run.ErrCallUnavailable) {
		httpserver.WriteError(w, 404, "not_found", "Not found.")
		return
	}
	if err != nil {
		httpserver.WriteJSON(w, 200, fields{"kind": "closed"})
		return
	}
	out := fields{"kind": box.State}
	switch box.State {
	case "accepted":
		out["sequence"] = box.Sequence
		if box.Format != "" {
			out["output_format"] = box.Format
		}
	case "ready":
		if r.Action == "publish_artifact" {
			file, err := wf.PublishCallFile(ctx, box.Parent, r.ChildIdentity, *op.Reference, slot)
			if err != nil {
				out = callFailure(err)
			} else {
				out = fields{"kind": "published", "file": file}
			}
			break
		}
		messages := make([]fields, 0, len(box.Page.Items))
		for _, m := range box.Page.Items {
			entry := fields{"sequence": m.Sequence, "payload": m.Payload}
			if m.Unavailable {
				entry["unavailable"] = true
			}
			if m.Question != 0 {
				entry["question_sequence"] = m.Question
			}
			if len(m.Materials) > 0 {
				refs, missing := wf.SupplementFiles(ctx, box.Parent, m.Materials)
				entry["materials"], entry["material_ids"] = refs, m.Materials
				if missing {
					entry["material_status"] = "material_unavailable"
				}
			}
			messages = append(messages, entry)
		}
		out["messages"], out["next_sequence"], out["has_more"] = messages, box.Page.Cursor, box.Page.More
	}
	httpserver.WriteJSON(w, 200, out)
}

func (a API) temporarySkill(w http.ResponseWriter, r *http.Request) {
	var req struct {
		childAttempt
		Name string `json:"name"`
	}
	if !agentPayload(w, r, &req) {
		return
	}
	id, ok := req.identity()
	if !ok || !run.ValidAssetName(req.Name, true) {
		httpserver.WriteError(w, 400, "invalid_request", "Invalid temporary skill request.")
		return
	}
	data, err := a.Service.TemporarySkill(r.Context(), id, req.Name)
	if err != nil {
		httpserver.WriteError(w, 404, "not_found", "Not found.")
		return
	}
	httpserver.WriteJSON(w, 200, data)
}
