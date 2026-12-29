package transport

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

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
