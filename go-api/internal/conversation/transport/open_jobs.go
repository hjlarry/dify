package transport

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func jobWaitSeconds(name, raw string, present bool, details *[]httpserver.InvalidInput) int {
	if !present {
		return 10
	}
	n, err := httpserver.OpenInteger(raw)
	problem := httpserver.InvalidInput{Loc: []any{name}}
	switch {
	case err != nil:
		problem.Type, problem.Message = "int_parsing", "Input should be a valid integer, unable to parse string as an integer"
	case n < 0:
		problem.Type, problem.Message = "greater_than_equal", "Input should be greater than or equal to 0"
	case n > 10:
		problem.Type, problem.Message = "less_than_equal", "Input should be less than or equal to 10"
	default:
		return n
	}
	*details = append(*details, problem)
	return 0
}

func rejectOpenJob(w http.ResponseWriter, err error) {
	if errors.Is(err, domain.ErrOpenJob) {
		httpserver.WriteError(w, 404, "job_not_found", domain.ErrOpenJob.Error())
		return
	}
	reject(w, err)
}

func (a API) openJob(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
	stop := r.Method == "POST"
	wait := 0
	if !stop {
		var issues []httpserver.InvalidInput
		q := r.URL.Query()
		wait = jobWaitSeconds("wait_seconds", q.Get("wait_seconds"), q.Has("wait_seconds"), &issues)
		if len(issues) > 0 {
			httpserver.ValidationFailed(w, issues...)
			return
		}
	}
	id, err := uuid.Parse(r.PathValue("job_id"))
	if err != nil {
		rejectOpenJob(w, domain.ErrOpenJob)
		return
	}
	j, err := a.Service.FindJob(r.Context(), openActor(c).Principal, id.String())
	if err != nil {
		rejectOpenJob(w, err)
		return
	}
	a.answerJob(w, r, j, c.App.AppID, time.Now().Add(time.Duration(wait)*time.Second), stop)
}

type jobResponse struct {
	conversation.JobView
	Hints []fields `json:"hints"`
	Note  *string  `json:"note"`
}

func (a API) answerJob(w http.ResponseWriter, r *http.Request, j *conversation.OpenJob, app string, deadline time.Time, stop bool) {
	v, err := j.Wait(r.Context(), deadline, stop, a.Launcher.Start)
	if err != nil {
		rejectOpenJob(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, jobState(v, app))
}

func jobState(v conversation.JobView, app string) jobResponse {
	result := jobResponse{JobView: v, Hints: []fields{}}
	switch v.Status {
	case "succeeded":
		if v.Conversation != nil && (v.Op == "run.console_app.advanced_chat" || v.Op == "test.console_app.advanced_chat") {
			result.Hints = append(result.Hints, openReplyHint(v.Op, app, *v.Conversation))
		}
	case "running", "paused":
		summary := "Wait for the result"
		if f := v.Form; f != nil {
			token, _ := f.Disposition(false)
			if v.Draft || token == "" {
				note := "The run waits for a form that this login cannot answer. A human must answer it in the Dify console."
				result.Note = &note
				summary = "After a human answers the form in the console, wait for the resumed run"
			} else {
				// Convert the typed form to the same JSON fields used by the stream.
				body, _ := json.Marshal(fields{"form_token": token, "inputs": f.Definition.Inputs, "actions": f.Definition.Actions})
				var data fields
				if json.Unmarshal(body, &data) == nil {
					result.Hints = append(result.Hints, openFormHints(data, app)...)
				}
				if len(result.Hints) > 0 {
					summary = "After submitting, wait for the resumed run"
				}
			}
		}
		result.Hints = append(result.Hints, fields{"op": "wait.job", "summary": summary, "input": fields{"app_id": app, "job_id": v.ID}})
	}
	return result
}

type jobStart struct {
	*conversation.OpenJob
	deadline time.Time
}

func (a API) startJob(w http.ResponseWriter, r *http.Request, c domain.Caller, op, follow string) (*jobStart, bool) {
	if r.Header.Get("X-Dify-Stream-Result") != "job" {
		return nil, true
	}
	var issues []httpserver.InvalidInput
	const seconds = "X-Dify-Job-Wait-Seconds"
	const idempotency = "Idempotency-Key"
	wait := jobWaitSeconds(seconds, r.Header.Get(seconds), r.Header.Values(seconds) != nil, &issues)
	key := r.Header.Get(idempotency)
	if r.Header.Values(idempotency) != nil {
		switch {
		case key == "":
			issues = append(issues, httpserver.InvalidInput{Type: "string_too_short", Loc: []any{idempotency}, Message: "String should have at least 1 character"})
		case utf8.RuneCountInString(key) > 128:
			issues = append(issues, httpserver.InvalidInput{Type: "string_too_long", Loc: []any{idempotency}, Message: "String should have at most 128 characters"})
		}
	}
	if len(issues) > 0 {
		httpserver.ValidationFailed(w, issues...)
		return nil, false
	}
	if c.Mode != "workflow" && c.Mode != "advanced-chat" {
		httpserver.WriteJSON(w, 422, fields{"code": "job_not_supported", "status": 422, "message": "Chat, agent and completion apps cannot run as a job.", "hint": "Call it without the job header to stream it."})
		return nil, false
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Second)
	job, fresh, err := a.Service.BeginJob(r.Context(), c, op, key, follow)
	if err != nil {
		rejectOpenJob(w, err)
		return nil, false
	}
	return &jobStart{OpenJob: job, deadline: deadline}, fresh
}

func (j *jobStart) discard(r *http.Request) {
	if j != nil {
		if err := j.Discard(r.Context()); err != nil {
			slog.WarnContext(r.Context(), "failed to release rejected job", "run_id", j.RunID())
		}
	}
}

// Check the payload before claiming a job. A duplicate skips file writes
// and admission. In either path free transfer capacity before any long wait.
func (a API) openStart(w http.ResponseWriter, r *http.Request, c identity.OpenCaller, mode string, draft bool, op string) (domain.Request, *jobStart, bool) {
	u := openUploads{caller: c, service: a.Service.Workflows.Knowledge}
	defer u.close()
	parsed, ok := u.runRequest(w, r, mode, draft)
	if !ok {
		return domain.Request{}, nil, false
	}
	req := parsed.Request
	job, fresh := a.startJob(w, r, req.Caller, op, "")
	if !fresh {
		if job != nil {
			u.close()
			a.answerJob(w, r, job.OpenJob, req.App, job.deadline, false)
		}
		return domain.Request{}, nil, false
	}
	if job != nil {
		req.JobRun = job.RunID()
	}
	if err := u.materialize(r.Context(), &req, parsed.variables, parsed.attachments); err != nil {
		job.discard(r)
		reject(w, err)
		return domain.Request{}, nil, false
	}
	return req, job, true
}

// Admission has committed the run before this point. Always hand it to the
// worker, even if recording a reply ID in Redis fails.
func (a API) launchOpen(w http.ResponseWriter, r *http.Request, j *jobStart, app, id, task, message, conversationID string) bool {
	if j == nil {
		a.Launcher.Start(id)
		return false
	}
	err := j.Attach(r.Context(), task, message, conversationID, id == "")
	a.Launcher.Start(id)
	if err != nil {
		rejectOpenJob(w, err)
		return true
	}
	a.answerJob(w, r, j.OpenJob, app, j.deadline, false)
	return true
}
