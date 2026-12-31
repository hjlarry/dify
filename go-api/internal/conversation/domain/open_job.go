package domain

import (
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

var ErrOpenJob = errtext.New("No job with this id exists for this app, or it has expired.")
var jobNamespace = uuid.MustParse("5c1f2f86-6a47-4d3e-9a39-2f0b8d7c4e21")

type JobOwner struct {
	Tenant string `json:"tenant_id"`
	App    string `json:"app_id"`
	Role   string `json:"caller_role"`
	User   string `json:"caller_id"`
}

func OwnerOf(p run.Principal) JobOwner {
	return JobOwner{Tenant: p.Tenant, App: p.App, User: p.User, Role: p.StoredRole()}
}

type JobEnding struct {
	Status  string  `json:"status"`
	Failure *string `json:"failure"`
	Error   *string `json:"error"`
}

// OpenJob is the 1.21.1 run_job record. It never contains request inputs,
// idempotency keys, messages or outputs. Those stay with the owned run.
type OpenJob struct {
	ID           string     `json:"id"`
	Owner        JobOwner   `json:"owner"`
	Mode         string     `json:"mode"`
	Op           string     `json:"op"`
	Started      string     `json:"started_at"`
	Run          string     `json:"run_id"`
	Task         *string    `json:"task_id"`
	Message      *string    `json:"message_id"`
	Conversation *string    `json:"conversation_id"`
	Stop         bool       `json:"stop_requested"`
	Ending       *JobEnding `json:"ending"`
}

func (j OpenJob) StartTime() (time.Time, error) {
	return time.Parse("2006-01-02T15:04:05", j.Started)
}

func NewOpenJob(c Caller, op, key, follow string) (OpenJob, error) {
	if !c.Principal.Valid() || c.Mode != "workflow" && c.Mode != "advanced-chat" || op == "" {
		return OpenJob{}, ErrInvalid
	}
	owner := OwnerOf(c.Principal)
	id := uuid.NewString()
	if key != "" {
		// A retry on a different operation by the same actor still names the
		// original job. The job ID grants no authority to read or stop it.
		name := owner.Tenant + ":" + owner.App + ":" + owner.Role + ":" + owner.User + ":" + key
		id = uuid.NewSHA1(jobNamespace, []byte(name)).String()
	}
	if follow == "" {
		follow = uuid.NewString()
	} else if uuid.Validate(follow) != nil {
		return OpenJob{}, run.ErrNoRun
	}
	return OpenJob{ID: id, Owner: owner, Mode: c.Mode, Op: op, Started: time.Now().UTC().Format("2006-01-02T15:04:05.000000"), Run: follow}, nil
}
