package transport

import (
	"context"
	"errors"
	"io/fs"
	"net/url"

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
