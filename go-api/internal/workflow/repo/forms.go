package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func runtimeForm(ctx context.Context, q *sqlc.Queries, arg sqlc.RuntimeFormParams) (domain.FormRecord, error) {
	var f domain.FormRecord
	r, err := q.RuntimeForm(ctx, arg)
	if err != nil {
		return f, noRow(err, domain.ErrNoForm)
	}
	f = domain.FormRecord{ID: r.ID, Tenant: r.Tenant, App: r.App, Run: r.RunID, Conversation: r.Conversation, Node: r.NodeID, Status: r.Status, Action: r.Action, Created: r.CreatedAt.Time, Expires: r.ExpirationTime.Time}
	if json.Unmarshal([]byte(r.FormDefinition), &f.Definition) != nil || json.Unmarshal([]byte(r.SubmittedData), &f.Data) != nil {
		return domain.FormRecord{}, domain.ErrFormData
	}
	f.Definition.Rendered = r.RenderedContent
	return f, nil
}

// FormByToken resolves just the recipient holding this token. Other delivery
// credentials are only available to the run's owner-scoped worker.
func (s Runs) FormByToken(ctx context.Context, token string) (domain.FormRecord, domain.Recipient, error) {
	if s.Pool == nil || token == "" || len(token) > 32 {
		return domain.FormRecord{}, domain.Recipient{}, domain.ErrNoForm
	}
	q := sqlc.New(s.Pool)
	r, err := q.FindRuntimeRecipient(ctx, token)
	if err != nil {
		return domain.FormRecord{}, domain.Recipient{}, noRow(err, domain.ErrNoForm)
	}
	f, err := runtimeForm(ctx, q, sqlc.RuntimeFormParams{FormID: r.ID, Tenant: r.Tenant, App: r.App, RunID: r.RunID})
	if err != nil {
		return domain.FormRecord{}, domain.Recipient{}, err
	}
	return f, domain.Recipient{ID: r.Recipient, Kind: r.RecipientType, Token: token, Payload: json.RawMessage(r.RecipientPayload)}, nil
}

func (s Runs) ExecutionForm(ctx context.Context, o domain.RunOwner, id, node string) (domain.FormRecord, error) {
	if !o.Valid() || uuid.Validate(id) != nil {
		return domain.FormRecord{}, domain.ErrNoForm
	}
	return executionForm(ctx, sqlc.New(s.Pool), o, id, node)
}
func executionForm(ctx context.Context, q *sqlc.Queries, o domain.RunOwner, id, node string) (domain.FormRecord, error) {
	f, err := runtimeForm(ctx, q, sqlc.RuntimeFormParams{FormID: id, Tenant: o.Tenant, App: o.App, RunID: o.Run})
	if err != nil {
		return domain.FormRecord{}, err
	}
	if f.Node != node || f.Conversation != o.Conversation {
		return domain.FormRecord{}, domain.ErrNoForm
	}
	recipients, err := q.RuntimeFormRecipients(ctx, id)
	if err != nil {
		return domain.FormRecord{}, err
	}
	for _, r := range recipients {
		f.Recipients = append(f.Recipients, domain.Recipient{ID: r.ID, Kind: r.RecipientType, Token: r.AccessToken, Payload: json.RawMessage(r.RecipientPayload)})
	}
	return f, nil
}

func addForm(ctx context.Context, q *sqlc.Queries, f domain.FormRecord, deliveries []domain.Delivery) error {
	b, err := json.Marshal(f.Definition)
	if err != nil {
		return err
	}
	if f.Created.IsZero() || f.Expires.IsZero() || f.Status != "waiting" {
		return domain.ErrFormData
	}
	err = q.CreateWorkflowForm(ctx, sqlc.CreateWorkflowFormParams{FormID: f.ID, Created: timestamp(f.Created), Tenant: f.Tenant, App: f.App, RunID: f.Run, Conversation: f.Conversation,
		Node: f.Node, Definition: string(b), Content: f.Definition.Rendered, Expires: timestamp(f.Expires)})
	if err != nil {
		return err
	}
	for _, d := range deliveries {
		if !json.Valid(d.Payload) {
			return domain.ErrFormData
		}
		if err = q.AddFormDelivery(ctx, sqlc.AddFormDeliveryParams{Delivery: d.ID, FormID: f.ID, Method: d.Kind, Config: d.Config, Payload: string(d.Payload)}); err != nil {
			return err
		}
		for _, r := range d.Recipients {
			if !json.Valid(r.Payload) || r.Token == "" {
				return domain.ErrFormData
			}
			if err = q.AddFormRecipient(ctx, sqlc.AddFormRecipientParams{Recipient: r.ID, FormID: f.ID, Delivery: d.ID, Kind: r.Kind, Payload: string(r.Payload), Token: r.Token}); err != nil {
				return err
			}
			if d.Kind == "email" && f.Run != "" {
				if err = q.QueueFormMail(ctx, sqlc.QueueFormMailParams{Recipient: r.ID, RunID: f.Run}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func wakePause(ctx context.Context, q *sqlc.Queries, run, pause string) error {
	if err := expectOne(q.MarkPauseResumed(ctx, sqlc.MarkPauseResumedParams{RunID: run, PauseID: pause})); err != nil {
		return err
	}
	if err := expectOne(q.SchedulePausedRun(ctx, run)); err != nil {
		return err
	}
	return expectOne(q.WakePausedExecution(ctx, sqlc.WakePausedExecutionParams{RunID: run, PauseID: pause}))
}

// All writers take the job and run locks before the pause and forms. A
// concurrent submission can finish a parallel form while the first branch
// is resuming. Recheck those forms here so that no wakeup is lost.
func (s Runs) Suspend(ctx context.Context, j domain.Job, p domain.Suspension, end domain.Completion) error {
	o, row := j.Owner, p.Pause
	if !row.Valid(o) || row.ID == j.PauseID || len(p.Forms)+len(p.Waits) == 0 || end.Run.Owner != o || end.Run.Task != j.Task || end.Run.Status != "paused" {
		return domain.ErrPause
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		seq, stop, err := lockRun(ctx, q, j)
		if err != nil {
			return err
		}
		if stop {
			return domain.ErrStopped
		}
		seq, err = recordChanges(ctx, q, j, seq, end.Changes)
		if err != nil {
			return err
		}
		if j.PauseID != "" {
			if err = expectOne(q.RetireOldPause(ctx, sqlc.RetireOldPauseParams{RunID: o.Run, Workflow: o.Workflow, PauseID: j.PauseID})); err != nil {
				return err
			}
			if err = q.RetirePauseReasons(ctx, j.PauseID); err != nil {
				return err
			}
		}
		if err = q.AddRunPause(ctx, sqlc.AddRunPauseParams{PauseID: row.ID, Workflow: o.Workflow, RunID: o.Run, ObjectKey: row.Key}); err != nil {
			return err
		}
		again := false
		seen := map[string]bool{}
		for _, item := range p.Forms {
			f := item.Record
			if f.Tenant != o.Tenant || f.App != o.App || f.Run != o.Run || f.Conversation != o.Conversation || f.Node == "" || seen[f.ID] {
				return domain.ErrPause
			}
			seen[f.ID] = true
			if len(item.Deliveries) > 0 {
				if err = addForm(ctx, q, f, item.Deliveries); err != nil {
					return err
				}
				if j.Message != "" {
					if err = expectOne(q.RecordChatflowForm(ctx, sqlc.RecordChatflowFormParams{ID: uuid.NewString(), Tenant: o.Tenant, Message: j.Message, Form: f.ID})); err != nil {
						return err
					}
				}
			} else {
				existing, err := runtimeForm(ctx, q, sqlc.RuntimeFormParams{Tenant: o.Tenant, App: o.App, RunID: o.Run, FormID: f.ID})
				if err != nil {
					return err
				}
				if existing.Node != f.Node || existing.Conversation != o.Conversation || existing.Status == "expired" {
					return domain.ErrPause
				}
				again = again || existing.Status == "submitted" || existing.Status == "timeout"
			}
			if err = q.AddPauseForm(ctx, sqlc.AddPauseFormParams{ID: uuid.NewString(), PauseID: row.ID, FormID: f.ID, Node: f.Node}); err != nil {
				return err
			}
		}
		for _, w := range p.Waits {
			if seen[w.ID] || uuid.Validate(w.ID) != nil || uuid.Validate(w.Execution) != nil || w.Frame == "" || w.Node == "" {
				return domain.ErrPause
			}
			seen[w.ID] = true
			if err = expectOne(q.AddExternalWait(ctx, sqlc.AddExternalWaitParams{ID: uuid.NewString(), PauseID: row.ID, WaitType: domain.ExternalAgentWait,
				WaitID: w.ID, Tenant: o.Tenant, App: o.App, RunID: o.Run, Node: w.Node, Execution: w.Execution, Frame: w.Frame})); err != nil {
				return err
			}
		}
		if err = endExecution(ctx, q, j, end, seq, row.ID); err != nil {
			return err
		}
		if again {
			return wakePause(ctx, q, o.Run, row.ID)
		}
		return nil
	})
}

// The pause id in the leased job is a single-use resume grant. Only the
// worker holding that lease may open the snapshot after the atomic wakeup.
func (s Runs) LoadPause(ctx context.Context, j domain.Job) (domain.Pause, error) {
	var row domain.Pause
	if uuid.Validate(j.PauseID) != nil {
		return row, domain.ErrPause
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, stop, err := lockRun(ctx, q, j); err != nil {
			return err
		} else if stop {
			return domain.ErrStopped
		}
		r, err := q.ReadRunPause(ctx, sqlc.ReadRunPauseParams{RunID: j.Owner.Run, Workflow: j.Owner.Workflow, PauseID: j.PauseID})
		if err != nil {
			return noRow(err, domain.ErrPause)
		}
		if !r.ResumedAt.Valid {
			return domain.ErrPause
		}
		row = domain.Pause{ID: r.ID, Workflow: r.Workflow, Run: r.RunID, Key: r.StateObjectKey}
		return nil
	})
	return row, err
}

func (s Runs) SubmitForm(ctx context.Context, sub domain.Submission, global time.Duration) error {
	if sub.Action == "" || sub.Token == "" || sub.Account != "" && sub.EndUser != "" {
		return domain.ErrFormData
	}
	b, err := json.Marshal(sub.Data)
	if err != nil {
		return domain.ErrFormData
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.LockFormExecution(ctx, sqlc.LockFormExecutionParams{Tenant: sub.Tenant, App: sub.App, RunID: sub.Run})
		if err != nil {
			return noRow(err, domain.ErrNoForm)
		}
		f, err := runtimeForm(ctx, q, sqlc.RuntimeFormParams{Tenant: sub.Tenant, App: sub.App, RunID: sub.Run, FormID: sub.Form})
		if err != nil {
			return err
		}
		if err = f.Active(time.Now(), global); err != nil {
			return err
		}
		if row.Stopping || row.State == "finished" || row.PauseID == "" {
			return domain.ErrFormExpired
		}
		n, err := q.AcceptRuntimeForm(ctx, sqlc.AcceptRuntimeFormParams{Action: sub.Action, Data: string(b), Account: sub.Account, EndUser: sub.EndUser, FormID: sub.Form, Tenant: sub.Tenant, App: sub.App, RunID: sub.Run, Recipient: sub.Recipient, Token: sub.Token, PauseID: row.PauseID, GlobalSecs: int64(global / time.Second)})
		if err != nil {
			return err
		}
		if n != 1 {
			if err = f.Active(time.Now(), global); err != nil {
				return err
			}
			return domain.ErrNoForm
		}
		if row.State == "paused" {
			return wakePause(ctx, q, sub.Run, row.PauseID)
		}
		return nil
	})
}

// WakeExternal atomically grants a single resume after the external worker
// commits the result. A delivery racing suspension is visible on the next scan.
func (s Runs) WakeExternal(ctx context.Context) (bool, error) {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		r, err := q.NextExternalResult(ctx, domain.ExternalAgentWait)
		if err != nil {
			return err
		}
		return wakePause(ctx, q, r.RunID, r.PauseID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ExpireForms claims one due pause across the worker fleet. A node deadline
// selects the timeout edge. The global deadline stops the whole workflow.
func (s Runs) ExpireForms(ctx context.Context, global time.Duration) (bool, error) {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		r, err := q.NextFormDeadline(ctx, int64(global/time.Second))
		if err != nil {
			return err
		}
		if !r.IsGlobal {
			if err = q.TimeoutPauseForms(ctx, sqlc.TimeoutPauseFormsParams{RunID: r.RunID, PauseID: r.PauseID}); err != nil {
				return err
			}
			return wakePause(ctx, q, r.RunID, r.PauseID)
		}
		if err = q.ExpireRunForms(ctx, sqlc.ExpireRunFormsParams{RunID: r.RunID, Tenant: r.Tenant, App: r.App}); err != nil {
			return err
		}
		if err = expectOne(q.GlobalFormStop(ctx, sqlc.GlobalFormStopParams{Tenant: r.Tenant, App: r.App, RunID: r.RunID, Failure: "Human input global timeout at node " + r.NodeID})); err != nil {
			return err
		}
		if err = expectOne(q.MarkPauseResumed(ctx, sqlc.MarkPauseResumedParams{RunID: r.RunID, PauseID: r.PauseID})); err != nil {
			return err
		}
		return expectOne(q.WakePausedExecution(ctx, sqlc.WakePausedExecutionParams{RunID: r.RunID, PauseID: r.PauseID}))
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s Runs) FormMembers(ctx context.Context, tenant string, everyone bool, ids []string) (map[string]string, error) {
	rows, err := sqlc.New(s.Pool).FormMembers(ctx, sqlc.FormMembersParams{Tenant: tenant, Everyone: everyone, Members: ids})
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Email
	}
	return out, nil
}

func (s Runs) ClaimMail(ctx context.Context, global time.Duration) (domain.FormMail, bool, error) {
	var mail domain.FormMail
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		lease := uuid.NewString()
		row, err := q.LeaseFormMail(ctx, lease)
		if err != nil {
			return err
		}
		mail.Recipient, mail.Lease = row.Recipient, lease
		active, err := q.ActiveFormMail(ctx, sqlc.ActiveFormMailParams{RunID: row.RunID, Recipient: row.Recipient, GlobalSecs: int64(global / time.Second)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var recipient struct{ Email string }
		var delivery struct {
			Config struct{ Subject, Body string }
		}
		if json.Unmarshal([]byte(active.RecipientPayload), &recipient) != nil || json.Unmarshal([]byte(active.ChannelPayload), &delivery) != nil {
			return nil
		}
		mail.Token, mail.Address, mail.Subject, mail.Body = active.AccessToken, recipient.Email, delivery.Config.Subject, delivery.Config.Body
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.FormMail{}, false, nil
	}
	return mail, err == nil, err
}

func (s Runs) SettleMail(ctx context.Context, m domain.FormMail, retry bool) error {
	q := sqlc.New(s.Pool)
	if retry {
		return leaseWrite(q.RetryFormMail(ctx, sqlc.RetryFormMailParams{Recipient: m.Recipient, Lease: m.Lease}))
	}
	return leaseWrite(q.CompleteFormMail(ctx, sqlc.CompleteFormMailParams{Recipient: m.Recipient, Lease: m.Lease}))
}
