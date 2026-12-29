package repo

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/metering"
)

type usageBatch struct {
	q       *sqlc.Queries
	project string
	start   time.Time
}

func (s Runs) withMetering(ctx context.Context, project string, start time.Time, run func(usageBatch) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		batch := usageBatch{q: sqlc.New(tx), project: project, start: start}
		payload := map[string]any{"started_at": metering.ISO(start)}
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		digest, err := metering.Digest(payload)
		if err != nil {
			return err
		}
		if err = batch.q.ActivateSandboxMetering(ctx, sqlc.ActivateSandboxMeteringParams{
			ID: uuid.NewString(), Project: project, StartAt: timestamp(start), Payload: raw, Digest: digest,
		}); err != nil {
			return err
		}
		activation, err := batch.event(ctx, "application", "metering_activated")
		if err != nil {
			return err
		}
		at, err := metering.Timestamp(activation.Payload["started_at"])
		if err != nil {
			return err
		}
		if !at.Equal(start) {
			return metering.ImmutableStart
		}
		return run(batch)
	})
}

func (s Runs) SandboxUsageState(ctx context.Context, project string, start time.Time) (metering.State, error) {
	state := metering.State{Enabled: true, Project: project, Start: start}
	err := s.withMetering(ctx, project, start, func(batch usageBatch) error {
		row, err := batch.q.SandboxMeteringState(ctx, project)
		if err != nil {
			return err
		}
		state.Checkpoint, state.FullScan = row.CheckpointAt.Time, row.FullScanAt.Time
		state.Diagnostics = metering.Diagnostics{Unresolved: row.UnresolvedEvents, Conflicts: row.ConflictEvents, Open: row.OpenExecutions, Unattributed: row.UnattributedExecutions}
		return nil
	})
	return state, err
}

func (s Runs) IngestSandboxUsage(ctx context.Context, project string, start time.Time, events []metering.Event) (metering.Counts, error) {
	var counts metering.Counts
	if len(events) == 0 || len(events) > 100 {
		return counts, metering.InvalidRequest
	}
	err := s.withMetering(ctx, project, start, func(batch usageBatch) error {
		for _, e := range events {
			now := time.Now().UTC().Truncate(time.Microsecond)
			delivery, err := e.Normalize(project, start, now)
			if err != nil {
				return err
			}
			if err = batch.ingest(ctx, delivery, now, &counts); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return metering.Counts{}, err
	}
	return counts, nil
}

func (b usageBatch) event(ctx context.Context, src, id string) (metering.Entry, error) {
	row, err := b.q.LockSandboxUsageEvent(ctx, sqlc.LockSandboxUsageEventParams{Project: b.project, Source: src, EventID: id})
	if err != nil {
		return metering.Entry{}, noRow(err, nil)
	}
	e := metering.Entry{ID: row.ID, Source: src, EventID: id, Type: row.EventType, SandboxID: row.SandboxID, ExecutionID: row.ExecutionID,
		Purpose: row.Purpose, Occurred: row.OccurredAt.Time, Processed: row.ProcessedAt.Time, Hash: row.CanonicalHash, Status: row.ProjectionStatus, Reason: row.Reason}
	for _, value := range []struct {
		raw  []byte
		dest any
	}{{row.Payload, &e.Payload}, {row.Resolution, &e.Resolution}, {row.PayloadVersions, &e.Versions}} {
		d := json.NewDecoder(bytes.NewReader(value.raw))
		d.UseNumber()
		if err = d.Decode(value.dest); err != nil {
			return metering.Entry{}, err
		}
	}
	return e, nil
}

func (b usageBatch) saveEvent(ctx context.Context, e metering.Entry) error {
	p := sqlc.SaveSandboxUsageEventParams{ID: e.ID, Project: b.project, Source: e.Source, EventID: e.EventID, EventType: e.Type, Sandbox: e.SandboxID, Execution: e.ExecutionID,
		Purpose: e.Purpose, OccurredAt: timestamp(e.Occurred), ProcessedAt: timestamp(e.Processed), Digest: e.Hash, Status: e.Status, Reason: e.Reason}
	var err error
	if p.Payload, err = json.Marshal(e.Payload); err != nil {
		return err
	}
	if p.Resolution, err = json.Marshal(e.Resolution); err != nil {
		return err
	}
	if p.Versions, err = json.Marshal(e.Versions); err != nil {
		return err
	}
	return expectOne(b.q.SaveSandboxUsageEvent(ctx, p))
}

func (b usageBatch) ingest(ctx context.Context, d metering.Delivery, now time.Time, counts *metering.Counts) error {
	if d.Canonical == nil {
		counts.Ignored++
		return nil
	}
	e, err := b.event(ctx, d.Source, d.ID)
	if err != nil {
		return err
	}
	if d.Source == "provider" && (!d.Started.IsZero() && d.Started.Before(b.start) || d.Started.IsZero() && !d.Occurred.IsZero() && d.Occurred.Before(b.start)) {
		if ignored, err := b.beforeActivation(ctx, &e, d, now); ignored || err != nil {
			counts.Ignored++
			return err
		}
	}
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	decision, err := e.Reconcile(d, now)
	if err != nil {
		return err
	}
	if decision.Project || !decision.Duplicate && e.Status == "conflict" {
		if err = b.projectExecution(ctx, &e, decision.Project, now); err != nil {
			return err
		}
	}
	if err = b.saveEvent(ctx, e); err != nil {
		return err
	}
	switch {
	case decision.Duplicate:
		counts.Duplicates++
	case e.Status == "conflict":
		counts.Conflicts++
	default:
		counts.Accepted++
	}
	return nil
}

func (b usageBatch) beforeActivation(ctx context.Context, e *metering.Entry, d metering.Delivery, now time.Time) (bool, error) {
	id, _ := d.Canonical["execution_id"].(string)
	x, err := b.execution(ctx, id)
	if err != nil {
		return false, err
	}
	if x.ID == "" && e.ID == "" {
		return true, nil
	}
	if !x.Started.IsZero() {
		return false, nil
	}
	if x.ID != "" {
		if err = expectOne(b.q.DropPreActivationExecution(ctx, sqlc.DropPreActivationExecutionParams{Project: b.project, ID: x.ID})); err != nil {
			return false, err
		}
	}
	if err = b.q.ExcludeSandboxEvents(ctx, sqlc.ExcludeSandboxEventsParams{Project: b.project, Execution: id}); err != nil {
		return false, err
	}
	if e.ID == "" {
		return true, nil
	}
	e.Exclude(d, now)
	if e.Source == "provider" && e.ExecutionID == id {
		e.Status, e.Reason = "applied", "execution_predates_activation"
	}
	return true, b.saveEvent(ctx, *e)
}
