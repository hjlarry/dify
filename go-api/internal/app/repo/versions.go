package repo

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Revisions(ctx context.Context, scope domain.Scope, f domain.Selection) ([]domain.Revision, error) {
	rows, err := sqlc.New(s.Pool).WorkflowRecords(ctx, sqlc.WorkflowRecordsParams{Tenant: scope.Tenant, App: scope.App,
		Selection: f.Version, NamedOnly: f.NamedOnly, CreatorID: f.Creator, PageSize: int32(f.Limit + 1), PageOffset: int32((f.Page - 1) * f.Limit)})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 && f.Version == "draft" {
		return nil, domain.ErrNoDraft
	}
	revisions := make([]domain.Revision, 0, len(rows))
	for _, r := range rows {
		w := r.Workflow
		env, err := domain.ParseVariables(w.EnvironmentVariables)
		if err != nil {
			return nil, err
		}
		conversation, err := domain.ParseVariables(w.ConversationVariables)
		if err != nil {
			return nil, err
		}
		change, err := changed(w)
		if err != nil {
			return nil, err
		}
		graph, err := domain.ProjectDraftAgents(w.Graph, r.DraftBindings)
		if err != nil {
			return nil, err
		}
		features := json.RawMessage(w.Features)
		if len(features) == 0 {
			features = json.RawMessage("{}")
		}
		if !json.Valid(features) {
			return nil, domain.Invalid("Invalid workflow features.")
		}
		revisions = append(revisions, domain.Revision{ID: change.ID, Version: w.Version, Number: w.VersionNumber, Hash: change.Hash,
			Graph: graph, Features: features, Conversation: conversation.Public(), Environment: env.Public(), Pipeline: []any{},
			MarkedName: w.MarkedName, MarkedComment: w.MarkedComment, ToolPublished: r.ToolPublished,
			Created: change.Created, Updated: change.Updated, CreatedBy: r.Creator, UpdatedBy: r.Editor})
	}
	return revisions, nil
}

func dropBindings(ctx context.Context, q *sqlc.Queries, scope domain.Scope, w sqlc.Workflow) error {
	return q.DropWorkflowBindings(ctx, sqlc.DropWorkflowBindingsParams{Tenant: scope.Tenant, App: scope.App, Workflow: w.ID.String(), Version: w.Version})
}

func (s *Store) Publish(ctx context.Context, scope domain.Scope, mark domain.Mark, policy domain.PublishPolicy) (domain.Change, error) {
	if err := mark.Validate(); err != nil {
		return domain.Change{}, err
	}
	var change domain.Change
	var published domain.Graph
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if !workflowApp(app.Mode) {
			return domain.ErrMissing
		}
		draft, err := draftForUpdate(ctx, q, scope)
		if err != nil {
			return err
		}
		if !draft.ID.Valid {
			return domain.ErrNoDraft
		}
		// Enterprise policy calls run outside this transaction. Verify that the
		// locked row is still the draft those checks authorized.
		if checked := policy.CheckedDraft; checked != nil && (checked.ID != draft.ID.String() || !checked.Updated.Equal(draft.UpdatedAt.Time)) {
			return domain.ErrDraftStale
		}
		graph, err := domain.InspectGraph([]byte(draft.Graph), true)
		if err != nil {
			return err
		}
		env, err := domain.ParseVariables(draft.EnvironmentVariables)
		if err != nil {
			return err
		}
		tool, err := q.WorkflowToolStatus(ctx, sqlc.WorkflowToolStatusParams{Tenant: scope.Tenant, App: scope.App})
		if err != nil {
			return err
		}
		if err := graph.ValidatePublish(policy, env, tool); err != nil {
			return err
		}
		if err := lockFiles(ctx, q, scope, sqlc.Workflow{}, draft); err != nil {
			return err
		}
		n, err := q.NextWorkflowNumber(ctx, sqlc.NextWorkflowNumberParams{Tenant: scope.Tenant, App: scope.App})
		if err != nil {
			return err
		}
		args := sqlc.PublishWorkflowParams{App: scope.App, Tenant: scope.Tenant, Account: scope.Account, Draft: draft.ID.String(),
			Version: time.Now().UTC().Format("2006-01-02 15:04:05.000000"), Number: n}
		if mark.Name != nil {
			args.MarkedName = *mark.Name
		}
		if mark.Comment != nil {
			args.MarkedComment = *mark.Comment
		}
		w, err := q.PublishWorkflow(ctx, args)
		if err != nil {
			return err
		}
		if w.Kind != nil && *w.Kind == "evaluation" {
			return domain.ErrForbidden
		}
		if err := copyBindings(ctx, q, scope, draft, w, policy.AgentTools); err != nil {
			return err
		}
		if app.Mode == "workflow" {
			if err := syncTriggers(ctx, q, scope, graph, true); err != nil {
				return err
			}
		}
		updated, err := q.SetActiveWorkflow(ctx, sqlc.SetActiveWorkflowParams{Tenant: scope.Tenant, App: scope.App, Workflow: w.ID.String(), Account: scope.Account})
		if err != nil {
			return err
		}
		if updated != 1 {
			return domain.ErrMissing
		}
		published = graph
		change, err = changed(w)
		return err
	})
	if err == nil {
		// Analyze the exact graph we published, after releasing the app lock.
		change.Warning = published.VariableWarning()
	}
	return change, err
}

func lockedVersion(ctx context.Context, q *sqlc.Queries, scope domain.Scope, id string) (sqlc.Workflow, error) {
	w, err := q.LockWorkflowVersion(ctx, sqlc.LockWorkflowVersionParams{Tenant: scope.Tenant, App: scope.App, Workflow: id})
	return w, missing(err, domain.ErrNoVersion)
}

func (s *Store) Restore(ctx context.Context, scope domain.Scope, id string) (domain.Change, error) {
	var change domain.Change
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if !workflowApp(app.Mode) {
			return domain.ErrMissing
		}
		source, err := lockedVersion(ctx, q, scope, id)
		if err != nil {
			return err
		}
		if source.Version == "draft" {
			return domain.ErrRestoreDraft
		}
		old, err := draftForUpdate(ctx, q, scope)
		if err != nil {
			return err
		}
		next, err := writeDraft(ctx, q, scope, old, source)
		if err != nil {
			return err
		}
		if err := dropBindings(ctx, q, scope, next); err != nil {
			return err
		}
		if err := copyBindings(ctx, q, scope, source, next, nil); err != nil {
			return err
		}
		if app.Mode == "workflow" {
			graph, err := domain.InspectGraph([]byte(next.Graph), true)
			if err != nil {
				return err
			}
			if err = syncTriggers(ctx, q, scope, graph, false); err != nil {
				return err
			}
		}
		change, err = changed(next)
		if err != nil {
			return err
		}
		// The import precondition belongs to this exact returned draft. A
		// later read could accidentally acknowledge another editor's write.
		doc, err := s.workflowDocument(ctx, q, scope, next, false)
		if err != nil {
			return err
		}
		change.DraftHash, err = doc.DraftHash()
		return err
	})
	return change, err
}

func (s *Store) MarkVersion(ctx context.Context, scope domain.Scope, id string, mark domain.Mark) error {
	if mark.Name == nil && mark.Comment == nil {
		return domain.Invalid("No valid fields to update")
	}
	if err := mark.Validate(); err != nil {
		return err
	}
	return s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if !workflowApp(app.Mode) {
			return domain.ErrMissing
		}
		_, err := q.MarkWorkflow(ctx, sqlc.MarkWorkflowParams{Tenant: scope.Tenant, App: scope.App, Account: scope.Account, Workflow: id, MarkedName: mark.Name, MarkedComment: mark.Comment})
		return missing(err, domain.ErrNoVersion)
	})
}

func (s *Store) DeleteVersion(ctx context.Context, scope domain.Scope, id string) error {
	return s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if !workflowApp(app.Mode) {
			return domain.ErrMissing
		}
		w, err := lockedVersion(ctx, q, scope, id)
		if err != nil {
			return err
		}
		if app.WorkflowID == id {
			return domain.ErrActive
		}
		if w.Version == "draft" {
			return domain.ErrDeleteDraft
		}
		used, err := q.WorkflowToolStatus(ctx, sqlc.WorkflowToolStatusParams{Tenant: scope.Tenant, App: scope.App, Version: w.Version})
		if err != nil {
			return err
		}
		if used {
			return domain.ErrVersionTool
		}
		if err := dropBindings(ctx, q, scope, w); err != nil {
			return err
		}
		n, err := q.RemoveWorkflow(ctx, sqlc.RemoveWorkflowParams{Tenant: scope.Tenant, App: scope.App, Workflow: id})
		if err != nil {
			return err
		}
		if n != 1 {
			return fmt.Errorf("workflow %s: %w", id, domain.ErrActive)
		}
		return nil
	})
}

// PublishedVersions reads just the version metadata. In particular this does
// not decode old graph schemas or resolve deleted creator accounts.
func (s *Store) PublishedVersions(ctx context.Context, scope domain.Scope, f domain.Selection) ([]domain.View, error) {
	if f.Page < 1 || f.Limit < 1 || f.Limit > 100 {
		return nil, domain.ErrInvalid
	}
	if f.Page-1 > math.MaxInt64/f.Limit {
		return []domain.View{}, nil
	}
	rows, err := sqlc.New(s.Pool).PublishedVersions(ctx, sqlc.PublishedVersionsParams{
		Tenant: scope.Tenant, App: scope.App, NamedOnly: f.NamedOnly, PageSize: int32(f.Limit + 1), PageOffset: int64(f.Page-1) * int64(f.Limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]domain.View, 0, len(rows))
	for _, row := range rows {
		var creator any
		if row.CreatedBy.Valid {
			creator = row.CreatedBy.String()
		}
		out = append(out, domain.View{"id": row.ID.String(), "marked_name": row.MarkedName, "marked_comment": row.MarkedComment,
			"created_by": creator, "created_at": row.CreatedAt.Time.Unix(), "current": row.IsCurrent})
	}
	return out, nil
}

func (s *Store) ReleaseSnapshot(ctx context.Context, scope domain.Scope) (domain.ReleaseSnapshot, error) {
	q := sqlc.New(s.Pool)
	rows, err := q.ReleaseSnapshot(ctx, sqlc.ReleaseSnapshotParams{Tenant: scope.Tenant, App: scope.App})
	if err != nil {
		return domain.ReleaseSnapshot{}, err
	}
	var out domain.ReleaseSnapshot
	for _, row := range rows {
		draft := row.Workflow.Version == "draft"
		if draft && out.Draft != nil {
			continue
		}
		doc, err := s.workflowDocument(ctx, q, scope, row.Workflow, false)
		if err != nil {
			return domain.ReleaseSnapshot{}, err
		}
		if !draft {
			out.Published = doc
			continue
		}
		out.Version = domain.DraftVersion{ID: row.Workflow.ID.String(), Updated: row.Workflow.UpdatedAt.Time}
		out.Draft, out.Mode, out.ServiceAPI, out.WebApp = doc, row.Mode, row.EnableApi, row.EnableSite
		if row.TestedGraph != "" {
			var tested map[string]any
			out.Tested = decodeObject(row.TestedGraph, &tested) == nil && tested != nil && doc.SameGraph(tested)
		}
	}
	if out.Draft == nil {
		return domain.ReleaseSnapshot{}, domain.ErrNoDraft
	}
	return out, nil
}
