package workflow

import (
	"context"
	"maps"
	"slices"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func (s *Service) callDownloadURI(o domain.CallFileOwner) func(string) (string, error) {
	ticket := domain.NewFileTicket(o, "")
	return func(id string) (string, error) {
		c := ticket
		c.ID = id
		return s.CallTicketURI("download", c)
	}
}

// Each structured-output attempt gets a private set of candidate grants.
// Only resolved file values in the successful result become visible to
// downstream nodes. Defaults, retries and untyped maps cannot confer access.
func (s *Service) nativeOutputs(files *adapter.Files, legacy nodes.NativeFile) nodes.NativeOutputFiles {
	return func(l *domain.CallLaunch, candidates map[string]bool) (nodes.NativeFile, func(engine.Fields) []string) {
		var p domain.CallParent
		if l != nil {
			p = l.Parent
		}
		o := domain.CallFileOwner{Parent: p, Native: p.Native}
		staged := map[string]knowledge.Upload{}
		sign := s.callDownloadURI(o)
		resolve := func(ctx context.Context, session domain.AgentSession, native string, ref engine.Fields) (engine.File, error) {
			if ref["transfer_method"] != "tool_file" || files.Storage.Store == nil {
				return legacy(ctx, session, native, ref)
			}
			reference, _ := ref["reference"].(string)
			id, err := domain.MaterialID(reference)
			if err != nil {
				return engine.File{}, err
			}
			u, err := files.Storage.Store.ToolFile(ctx, session.Scope.Owner.Tenant, id)
			if err != nil {
				return engine.File{}, err
			}
			if u.AgentRun == "" {
				return legacy(ctx, session, native, ref)
			}
			if l == nil || !candidates[id] || !o.Valid() || p.Surface != "workflow" || native != l.Native || p.Principal != session.Scope.Owner.Principal() ||
				p.Execution != session.Scope.Execution || p.WorkflowRun != session.Scope.Owner.Run || p.Agent != session.Agent || p.Config.Snapshot != session.SnapshotID {
				return engine.File{}, domain.ErrCallFileDenied
			}
			owner, err := s.ReopenCallFile(ctx, p.ID, p.Native, "", false)
			if err != nil {
				return engine.File{}, err
			}
			u, err = s.CallContent(ctx, owner, "tool_file", id)
			if err != nil {
				return engine.File{}, err
			}
			scope := adapter.Files{Job: files.Job, Storage: files.Storage}
			scope.PublishTool(u, sign)
			file, err := scope.Resolve(ctx, ref, false)
			if err == nil {
				staged[id] = u
			}
			return file, err
		}
		publish := func(values engine.Fields) []string {
			if len(staged) == 0 {
				return nil
			}
			approved := map[string]bool{}
			grant := func(v any) {
				f, ok := v.(engine.File)
				if !ok || f.TransferMethod != "tool_file" {
					return
				}
				if u, ok := staged[f.RelatedID()]; ok {
					files.PublishTool(u, sign)
					approved[u.ID] = true
				}
			}
			for _, v := range values {
				if list, ok := v.([]any); ok {
					for _, item := range list {
						grant(item)
					}
				} else {
					grant(v)
				}
			}
			return slices.Sorted(maps.Keys(approved))
		}
		return resolve, publish
	}
}
