package transport

import (
	"bufio"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"

	apps "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

const (
	messageCalls   = "/logs/{conversation}/messages/{message}/agent-calls"
	nativeCalls    = "/logs/agent-calls/{source}"
	publishedCalls = "/workflow-app-logs/{run_id}"
	draftCalls     = "/workflows/draft/nodes/{node}/last-run/{execution}/agent-calls"
)

func (a API) callLogRoutes(mux *http.ServeMux) {
	a.console(mux, "GET", publishedCalls+"/node-executions/{execution}/agent-calls", "app_log_and_annotation", a.readCallLogs)
	a.console(mux, "GET", draftCalls, "app_view_layout", a.readCallLogs)
	a.agentLog(mux, messageCalls, a.readCallLogs)
	// ServeMux cannot order /logs/agent-calls/{source} against
	// /logs/{conversation}/messages. Leave the fixed messages suffix
	// to the more specific handler and narrow this fallback below.
	a.agentLog(mux, "/logs/{category}/{source}", a.readCallLogs)
	const delivery = "/{call}/files/{file}"
	a.console(mux, "GET", publishedCalls+"/agent-calls"+delivery, "app_log_and_annotation", a.callLogFile)
	a.console(mux, "GET", draftCalls+delivery, "app_view_layout", a.callLogFile)
	a.agentLog(mux, messageCalls+delivery, a.callLogFile)
	a.agentLog(mux, nativeCalls+"/children"+delivery, a.callLogFile)
}

func (a API) agentLog(mux *http.ServeMux, path string, action consoleAction) {
	mux.HandleFunc("GET /console/api/agent/{agent}"+path, a.Required(func(w http.ResponseWriter, r *http.Request) {
		if category := r.PathValue("category"); category != "" && category != "agent-calls" {
			reject(w, domain.ErrNoRun)
			return
		}
		sc, err := a.Apps.Authorize(r.Context(), "", "", false)
		if err != nil {
			reject(w, err)
			return
		}
		sc.Agent = r.PathValue("agent")
		sc, err = a.Apps.MonitorAgent(r.Context(), sc, "agent_log_manage")
		if err != nil {
			if errors.Is(err, apps.ErrAgentMissing) && r.PathValue("file") != "" && r.PathValue("message") != "" {
				denyCallFile(w)
				return
			}
			reject(w, err)
			return
		}
		action(w, r, domain.Principal{Tenant: sc.Tenant, App: sc.App, User: sc.Account, Role: "account"}, "agent")
	}))
}

func callLogOrigin(r *http.Request, p domain.Principal, mode string) (domain.CallLogOrigin, error) {
	o := domain.CallLogOrigin{Principal: p, Mode: mode, Node: r.PathValue("node")}
	for name, value := range map[string]*string{"agent": &o.Agent, "conversation": &o.Conversation, "message": &o.Message, "source": &o.SourceCall, "execution": &o.Execution, "run_id": &o.Run} {
		if raw := r.PathValue(name); raw != "" {
			id, err := uuid.Parse(raw)
			if err != nil {
				return o, domain.ErrNoRun
			}
			*value = id.String()
		}
	}
	return o, nil
}

func denyCallFile(w http.ResponseWriter) {
	httpserver.WriteError(w, 403, "forbidden", "permission_denied")
}

func (a API) callLogFile(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	o, err := callLogOrigin(r, p, mode)
	if err != nil {
		reject(w, err)
		return
	}
	file, err := a.Service.Runs.CallLogFile(r.Context(), o, r.PathValue("call"), r.PathValue("file"))
	if errors.Is(err, domain.ErrCallFileDenied) {
		denyCallFile(w)
		return
	}
	if err != nil {
		reject(w, err)
		return
	}
	if file.Key == "" {
		httpserver.WriteError(w, 404, "not_found", "file_deleted")
		return
	}
	reader, size, err := a.Service.Knowledge.Files.Objects.Stream(r.Context(), file.Key)
	if errors.Is(err, fs.ErrNotExist) {
		httpserver.WriteError(w, 404, "not_found", "file_deleted")
		return
	}
	if err != nil {
		denyCallFile(w)
		return
	}
	defer func() { _ = reader.Close() }()
	writeLogDelivery(w, file, reader, size)
}

func writeLogDelivery(w http.ResponseWriter, file domain.LogDelivery, reader io.Reader, size int64) {
	if file.Size < 0 || size >= 0 && size != file.Size {
		denyCallFile(w)
		return
	}
	// Some object stores defer authorization and existence checks until the
	// first read. Resolve that read before committing a successful download.
	body := bufio.NewReader(reader)
	first, err := body.Peek(int(min(int64(body.Size()), max(1, file.Size))))
	if errors.Is(err, fs.ErrNotExist) {
		httpserver.WriteError(w, 404, "not_found", "file_deleted")
		return
	}
	if err != nil && (file.Size != 0 || !errors.Is(err, io.EOF)) || int64(len(first)) > file.Size {
		denyCallFile(w)
		return
	}
	h := w.Header()
	h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+strings.ReplaceAll(url.QueryEscape(file.Name), "+", "%20"))
	h.Set("Content-Length", strconv.FormatInt(file.Size, 10))
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.CopyN(w, body, file.Size)
}
