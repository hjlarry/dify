package transport

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type API struct {
	BindingKey     *domain.SpaceBindingKey
	Background     SpacePublisher
	Catalog        usecase.ModelCatalog
	Remote         RemoteFiles
	scoped         *http.ServeMux
	documentRoutes *http.ServeMux
	Service        *usecase.Service
	Required       func(http.HandlerFunc) http.HandlerFunc
}
type action func(http.ResponseWriter, *http.Request, domain.Scope) error
type object = domain.Object

const (
	console = "/console/api/datasets"
	service = "/v1/datasets"
	maxBody = 16 << 20
)

func writeError(w http.ResponseWriter, err error) {
	var reason *identity.Rejection
	if !errors.As(err, &reason) {
		httpserver.WriteError(w, 503, "service_unavailable", "Service temporarily unavailable.")
	} else if reason.Status == 401 {
		w.Header().Set("WWW-Authenticate", `Bearer realm="api"`)
		httpserver.WriteAccessError(w, reason.Status, reason.Code, reason.Message)
	} else {
		httpserver.WriteError(w, reason.Status, reason.Code, reason.Message)
	}
}
func respond(w http.ResponseWriter, status int, data any, err error) error {
	if err == nil {
		if status == 204 {
			w.WriteHeader(status)
		} else {
			httpserver.WriteJSON(w, status, data)
		}
	}
	return err
}
func success(w http.ResponseWriter, err error) error {
	return respond(w, 200, object{"result": "success"}, err)
}

func (a API) handle(mux *http.ServeMux, method, path, scene string, admin bool, fn action) {
	public := strings.HasPrefix(path, "/v1/")
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var scope domain.Scope
		var err error
		id := r.PathValue("dataset")
		if id != "" {
			parsed, e := uuid.Parse(id)
			if e != nil {
				writeError(w, domain.ErrMissing)
				return
			}
			id = parsed.String()
		}
		if public {
			token := identity.Bearer(r.Header.Get("Authorization"))
			scope, err = a.Service.Store.Authenticate(r.Context(), token, id)
			if err == nil {
				err = a.admit(r, scope.Tenant, strings.TrimPrefix(path, service))
			}
		} else {
			scope, err = a.Service.Console(r.Context(), id, scene, admin)
		}
		if err == nil {
			err = fn(w, r, scope)
		}
		if err != nil {
			writeError(w, err)
		}
	}
	if !public {
		handler = a.Required(handler)
	}
	if strings.Contains(path, "/{document}") {
		mux = a.documentRoutes
	} else if strings.Contains(path, "/{dataset}") {
		mux = a.scoped
	}
	mux.HandleFunc(method+" "+path, handler)
}

func (a API) consoleStorage(addSegment bool, next action) action {
	return func(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
		if !scope.Service() {
			if err := a.Service.CheckConsoleStorage(r.Context(), scope.Tenant, addSegment); err != nil {
				return err
			}
		}
		return next(w, r, scope)
	}
}

func (a API) both(mux *http.ServeMux, method, path, scene string, fn action) {
	for _, base := range []string{console, service} {
		a.handle(mux, method, base+path, scene, false, fn)
	}
}

func (a API) Register(root *http.ServeMux) {
	// Flask constrains <uuid:dataset_id> before choosing a handler. Split
	// collections from dataset paths so e.g. /external-knowledge-api/{id}
	// and /{dataset}/metadata cannot collide in net/http's pattern matcher.
	mux := http.NewServeMux()
	a.scoped = http.NewServeMux()
	a.documentRoutes = http.NewServeMux()
	a.files(root)
	a.deploymentFiles(root)
	a.websites(root)
	a.notion(root)
	a.credentials(root)
	a.handle(root, "GET", "/v1/workspaces/current/models/model-types/{type}", "", false, a.availableModels)
	for _, base := range []string{console, service} {
		root.Handle(base, mux)
		root.HandleFunc(base+"/", func(w http.ResponseWriter, r *http.Request) {
			key, tail, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, base+"/"), "/")
			if uuid.Validate(key) == nil {
				// /documents/status/{action}/batch is a collection operation.
				// The document UUID converter excludes it from segment routes.
				if rest, ok := strings.CutPrefix(tail, "documents/"); ok {
					id, _, _ := strings.Cut(rest, "/")
					if uuid.Validate(id) == nil && (base != service || !strings.HasSuffix(rest, "/indexing-status")) {
						a.documentRoutes.ServeHTTP(w, r)
						return
					}
				}
				a.scoped.ServeHTTP(w, r)
				return
			}
			mux.ServeHTTP(w, r)
		})
	}
	a.documents(mux)
	a.estimates(mux)
	a.segments(mux)
	a.both(mux, "POST", "/{dataset}/hit-testing", "dataset_retrieval_recall", a.hitTest)
	a.handle(mux, "POST", service+"/{dataset}/retrieve", "", false, a.hitTest)
	a.datasetInfo(mux)
	a.handle(mux, "POST", console+"/{dataset}/knowledge-fs-upgrades", "dataset_edit", false, a.startUpgrade)
	a.handle(mux, "POST", console+"/{dataset}/knowledge-fs-upgrades/{upgrade}", "dataset_edit", false, a.retryUpgrade)
	a.handle(mux, "GET", console+"/{dataset}/knowledge-fs-upgrades", "dataset_readonly", false, a.prepareUpgrade)
	a.handle(mux, "GET", console+"/knowledge-fs-upgrade-jobs", "", false, a.recoverableUpgrades)
	a.handle(mux, "GET", console+"/{dataset}/knowledge-fs-upgrades/{upgrade}", "dataset_readonly", false, a.upgradeStatus)
	a.metadata(mux)
	a.external(mux)
	a.tags(mux)
	a.both(mux, "GET", "", "", a.list)
	a.both(mux, "POST", "", "dataset_create_and_management", a.save)
	a.both(mux, "GET", "/{dataset}", "dataset_readonly", a.detail)
	a.both(mux, "PATCH", "/{dataset}", "dataset_edit", a.save)
	a.both(mux, "DELETE", "/{dataset}", "dataset_delete", a.remove)
	a.handle(mux, "GET", console+"/{dataset}/permission-part-users", "dataset_readonly", false, a.members)
	for _, path := range []string{"/api-keys", "/{dataset}/api-keys"} {
		for _, method := range []string{"GET", "POST"} {
			a.handle(mux, method, console+path, "dataset_api_key_manage", path == "/api-keys", a.keys)
		}
		a.handle(mux, "DELETE", console+path+"/{key}", "dataset_api_key_manage", true, a.keys)
	}
	a.handle(mux, "POST", console+"/{dataset}/api-keys/{status}", "dataset_edit", false, a.enableAPI)
}

func pageFilter(r *http.Request, fallback, max int) (domain.FilterPage, error) {
	q := r.URL.Query()
	f := domain.FilterPage{Page: 1, Limit: fallback, Keyword: q.Get("keyword")}
	var err error
	if raw := q.Get("page"); raw != "" {
		f.Page, err = strconv.Atoi(raw)
		if err != nil || f.Page < 1 || f.Page > 1<<31-1 {
			return f, domain.Invalid("Invalid page.")
		}
	}
	if raw := q.Get("limit"); raw != "" {
		f.Limit, err = strconv.Atoi(raw)
		if err != nil || f.Limit < 1 {
			return f, domain.Invalid("Invalid limit.")
		}
	}
	if f.Limit > max {
		f.Limit = max
	}
	return f, nil
}
func (a API) list(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	f, err := pageFilter(r, 20, 100)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	all, _ := strconv.ParseBool(q.Get("include_all"))
	filter := domain.DatasetFilter{FilterPage: f, All: all, Tags: q["tag_ids"]}
	if !scope.Service() {
		filter.IDs = q["ids"]
		filter.Creators = q["creator_ids"]
	}
	page, err := a.Service.List(r.Context(), scope, filter)
	return respond(w, 200, page, err)
}
func (a API) detail(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	row, err := a.Service.Detail(r.Context(), scope)
	return respond(w, 200, row, err)
}
func (a API) members(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	row, err := a.Service.Store.Dataset(r.Context(), scope)
	ids, _ := row["partial_member_list"].([]string)
	if ids == nil {
		ids = []string{}
	}
	return respond(w, 200, object{"data": ids}, err)
}
func (a API) save(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	var d domain.DatasetChange
	if !httpserver.DecodeJSON(w, r, &d, maxBody) {
		return nil
	}
	status := 200
	if scope.Dataset == "" && !scope.Service() {
		status = 201
	}
	row, err := a.Service.Save(r.Context(), scope, d)
	return respond(w, status, row, err)
}
func (a API) remove(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	return respond(w, 204, nil, a.Service.Store.RemoveDataset(r.Context(), scope))
}
func (a API) keys(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	switch r.Method {
	case "POST":
		b := &domain.KeyBindings{Datasets: []string{}, Spaces: []string{}}
		status := 201
		if scope.Dataset == "" {
			status = 200
			if r.ContentLength != 0 && !httpserver.DecodeJSON(w, r, &b, maxBody) {
				return nil
			}
		}
		if b == nil || b.Spaces == nil || b.Datasets == nil {
			return identity.Reject(400, "bad_request", "dataset_ids and knowledge_space_ids must be lists of strings.")
		}
		key, err := a.Service.Store.CreateKey(r.Context(), scope, *b)
		return respond(w, status, key, err)
	case "DELETE":
		return respond(w, 204, nil, a.Service.Store.DeleteKey(r.Context(), scope, r.PathValue("key")))
	default:
		keys, err := a.Service.Store.Keys(r.Context(), scope)
		return respond(w, 200, object{"data": keys}, err)
	}
}
func (a API) enableAPI(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	status := r.PathValue("status")
	if status != "enable" && status != "disable" {
		return domain.Invalid("Invalid status.")
	}
	return success(w, a.Service.Store.EnableAPI(r.Context(), scope, status == "enable"))
}

func (a API) hitTest(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var req domain.HitRequest
	if !httpserver.DecodeJSON(w, r, &req, maxBody) {
		return nil
	}
	result, err := a.Service.HitTest(r.Context(), s, req)
	return respond(w, 200, result, err)
}

// Apply admission to the same registered route patterns as the dataset API.
// Tags, ordinary reads and document status changes use separate permissions.
func (a API) admit(r *http.Request, tenant, path string) error {
	if r.Method == "GET" && path != doc+"/download" || strings.HasPrefix(path, "/tags") || path == docs+"/status/{action}" {
		return nil
	}
	write := r.Method != "DELETE"
	paid := path == segments || path == child || path == children
	vector := write && (paid || path == segment || path == doc || strings.HasPrefix(path, doc+"/update") || strings.HasPrefix(path, "/{dataset}/document/create"))
	return a.Service.CheckKnowledgeWrite(r.Context(), tenant, vector, paid)
}

func (a API) availableModels(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	if a.Catalog == nil {
		return identity.ErrUnavailable
	}
	rows, err := a.Catalog.AvailableModels(r.Context(), provider.Scope{Tenant: scope.Tenant, Account: scope.Account}, r.PathValue("type"))
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, object{"data": rows})
	return nil
}
