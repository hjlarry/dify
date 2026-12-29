package repo

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/metering"
)

func (b usageBatch) execution(ctx context.Context, id string) (metering.Execution, error) {
	if id == "" {
		return metering.Execution{}, nil
	}
	row, err := b.q.LockSandboxExecution(ctx, sqlc.LockSandboxExecutionParams{Project: b.project, Execution: id})
	if err != nil {
		return metering.Execution{}, noRow(err, nil)
	}
	x := metering.Execution{
		ID: row.ID, SandboxID: row.SandboxID, ExecutionID: id,
		Owner:       metering.Owner{Tenant: row.Tenant, App: row.App, Agent: row.Agent, Binding: row.Binding, Workspace: row.Workspace},
		Attribution: row.AttributionStatus, Template: row.TemplateID, Build: row.TemplateBuildID, Memory: row.MemoryMib,
		Started: row.StartedAt.Time, StartSource: row.StartSource, Precision: row.PrecisionMs, Terminal: row.TerminalEventAt.Time,
		Duration: row.MeteredDurationMs, Source: row.MeasurementSource, State: row.State, Quality: row.Quality, CloseReason: row.CloseReason,
		TerminalEvent: row.TerminalEvent, Reconciled: row.LastReconciledAt.Time, Revision: row.Revision,
	}
	if row.VcpuCount != nil {
		n := int64(*row.VcpuCount)
		x.CPU = &n
	}
	return x, nil
}

// Treat provider metadata as a hint. Both stored backend references must
// match this physical sandbox, even when the IDs are otherwise valid.
func (b usageBatch) owner(ctx context.Context, e *metering.Entry) (metering.Owner, bool, error) {
	var empty metering.Owner
	m, _ := e.Canonical()["metadata"].(map[string]any)
	tenant, _ := m["dify.tenant_id"].(string)
	binding, _ := m["dify.binding_id"].(string)
	tid, err := uuid.Parse(tenant)
	if err != nil {
		return empty, false, nil
	}
	bid, err := uuid.Parse(binding)
	if err != nil {
		return empty, false, nil
	}
	row, err := b.q.VerifiedSandboxOwner(ctx, sqlc.VerifiedSandboxOwnerParams{Tenant: tid.String(), Binding: bid.String(), Project: b.project, Sandbox: e.SandboxID})
	if err != nil {
		return empty, false, noRow(err, nil)
	}
	if v := m["dify.agent_id"]; v != nil && v != row.Agent {
		return empty, false, nil
	}
	if v := m["dify.workspace_id"]; v != nil && v != row.Workspace {
		return empty, false, nil
	}
	return metering.Owner{Tenant: row.Tenant, App: row.App, Agent: row.Agent, Binding: row.Binding, Workspace: row.Workspace}, row.OtherOwner, nil
}

func (b usageBatch) projectExecution(ctx context.Context, e *metering.Entry, project bool, now time.Time) error {
	x, err := b.execution(ctx, e.ExecutionID)
	if err != nil {
		return err
	}
	before := x.Revision
	if project {
		excluded, err := b.q.ExcludedSandboxExecution(ctx, sqlc.ExcludedSandboxExecutionParams{Project: b.project, Execution: e.ExecutionID})
		if err != nil {
			return err
		}
		owner, other, err := b.owner(ctx, e)
		if err != nil {
			return err
		}
		if err = x.Project(e, uuid.NewString(), b.start, now, excluded, owner, other); err != nil {
			return err
		}
	} else {
		x.MarkConflict()
	}
	if x.ID == "" || before == x.Revision {
		return nil
	}
	return expectOne(b.q.SaveSandboxExecution(ctx, sqlc.SaveSandboxExecutionParams{
		ID: x.ID, Project: b.project, Sandbox: x.SandboxID, Execution: x.ExecutionID, Tenant: x.Tenant, App: x.App, Agent: x.Agent, Binding: x.Binding, Workspace: x.Workspace,
		Attribution: x.Attribution, TemplateID: x.Template, TemplateBuildID: x.Build, Cpu: x.CPU, MemoryMib: x.Memory, StartedAt: timestamp(x.Started),
		StartSource: x.StartSource, PrecisionMs: x.Precision, TerminalEventAt: timestamp(x.Terminal), DurationMs: x.Duration, MeasurementSource: x.Source,
		State: x.State, Quality: x.Quality, CloseReason: x.CloseReason, TerminalEvent: x.TerminalEvent, ReconciledAt: timestamp(x.Reconciled), Revision: x.Revision,
	}))
}
