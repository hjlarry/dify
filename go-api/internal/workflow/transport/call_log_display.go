package transport

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"slices"

	apps "github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func hiddenLog(err error) bool {
	var rejection *identity.Rejection
	return errors.Is(err, domain.ErrNoRun) || errors.As(err, &rejection) && (rejection.Status == 403 || rejection.Status == 404)
}

func (a API) logTargetApp(ctx context.Context, p domain.Principal, agent string) (string, error) {
	sc, err := a.Apps.MonitorAgent(ctx, apps.Scope{Tenant: p.Tenant, Account: p.User, Agent: agent}, "agent_log_manage")
	if hiddenLog(err) {
		return "", nil
	}
	return sc.App, err
}

func (a API) nativeLog(ctx context.Context, p domain.Principal, agent, source string) (*domain.NativeLogTarget, error) {
	app, err := a.logTargetApp(ctx, p, agent)
	if err != nil || app == "" {
		return nil, err
	}
	p.App = app
	target, err := a.Service.Runs.NativeLog(ctx, domain.CallLogOrigin{Principal: p, Agent: agent, SourceCall: source})
	if hiddenLog(err) {
		return nil, nil
	}
	return target, err
}

func fileLink(o domain.CallLogOrigin, call, id string) string {
	tail := "/" + call + "/files/" + id
	switch {
	case o.SourceCall != "":
		return "/console/api/agent/" + o.Agent + "/logs/agent-calls/" + o.SourceCall + "/children" + tail
	case o.Message != "":
		return "/console/api/agent/" + o.Agent + "/logs/" + o.Conversation + "/messages/" + o.Message + "/agent-calls" + tail
	case o.Node != "":
		return "/console/api/apps/" + o.App + "/workflows/draft/nodes/" + url.PathEscape(o.Node) + "/last-run/" + o.Execution + "/agent-calls" + tail
	default:
		return "/console/api/apps/" + o.App + "/workflow-app-logs/" + o.Run + "/agent-calls" + tail
	}
}

func (a API) displayFiles(ctx context.Context, o domain.CallLogOrigin, d *domain.CallLogDetail) {
	files := a.Service.Knowledge.Files
	if icon := d.TargetIcon; icon != nil && icon.Type == "image" {
		d.TargetIcon = nil
		if owned, err := files.Store.Upload(ctx, o.Tenant, *icon.Icon); err == nil {
			if src, err := files.URL(owned.ID, "image", false); err == nil {
				d.TargetIcon = &domain.CallTargetIcon{Type: "image", URL: &src}
			}
		}
	}
	checked := map[string]string{}
	for i := range d.Files {
		file := &d.Files[i]
		if file.Key == "" {
			continue
		}
		state, ok := checked[file.ID]
		if !ok {
			state = "permission_denied"
			reader, size, err := files.Objects.Stream(ctx, file.Key)
			if err == nil {
				reader.Close()
				if file.Size >= 0 && (size < 0 || size == int64(file.Size)) {
					state = "available"
				}
			} else if errors.Is(err, fs.ErrNotExist) {
				state = "deleted"
			}
			checked[file.ID] = state
		}
		file.Availability = state
		if state == "available" {
			file.Download = fileLink(o, d.ID, file.ID)
		} else {
			file.Source = ""
		}
	}
}

func (a API) logLocation(ctx context.Context, from domain.CallLogOrigin, h *domain.CallLinkOwner, caller bool) (*domain.CallLogLocation, error) {
	if h == nil {
		return nil, nil
	}
	if h.SameParent {
		return from.Location(h.Call), nil
	}
	p := from.Principal
	p.App = h.App
	o := domain.CallLogOrigin{Principal: p}
	if caller {
		var visible apps.Filter
		_, err := a.Apps.AgentVisibility(ctx, apps.Scope{Tenant: p.Tenant, Account: p.User}, &visible)
		if err != nil || !visible.Unrestricted && !slices.Contains(visible.Permitted, h.Agent) {
			return nil, nil
		}
	}
	if h.Surface == "workflow" {
		if !caller {
			if h.App != from.App || h.Run == "" || from.Execution == "" {
				return nil, nil
			}
			o = from
		} else {
			_, err := a.Apps.Authorize(ctx, p.App, "app_log_and_annotation", false)
			if hiddenLog(err) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			o.Mode, err = a.Service.Runs.AppMode(ctx, p.Tenant, p.App)
			if errors.Is(err, domain.ErrNoWorkflow) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
		}
	} else {
		app, err := a.logTargetApp(ctx, p, h.Agent)
		if err != nil || app != h.App {
			return nil, err
		}
		o.Agent, o.SourceCall = h.Agent, h.SourceCall
		if h.SourceCall == "" {
			if h.Message == "" || h.Conversation == "" {
				return nil, nil
			}
			o.Message, o.Conversation = h.Message, h.Conversation
		}
	}
	loc, err := a.Service.Runs.ResolveLogLink(ctx, o, *h, caller)
	if hiddenLog(err) {
		return nil, nil
	}
	return loc, err
}

func (a API) callLinks(ctx context.Context, o domain.CallLogOrigin, result *domain.CallInspection) error {
	var err error
	result.Caller, err = a.logLocation(ctx, o, result.CallerOwner, true)
	if err != nil {
		return err
	}
	d := result.Detail
	if d == nil {
		return nil
	}
	d.PreviousLocation, err = a.logLocation(ctx, o, d.PreviousOwner, false)
	if err != nil {
		return err
	}
	trace := d.TraceOwner
	if trace == nil || d.TargetKind == "dify" && d.TargetExecution == nil {
		return nil
	}
	if trace.Agent != "" {
		err = a.Apps.AgentAccess(ctx, apps.Scope{Tenant: o.Tenant, Account: o.User, Agent: trace.Agent}, "agent_log_manage", true)
	} else {
		_, err = a.Apps.Authorize(ctx, trace.App, "app_log_and_annotation", false)
	}
	if hiddenLog(err) {
		return nil
	}
	if err == nil {
		d.Trace = trace
	}
	return err
}
