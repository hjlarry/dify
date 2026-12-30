package transport

import (
	"net/http"
	"strings"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const serviceSpace = "/v1/knowledge-fs/spaces/{control_space_id}"

type productAction func(http.ResponseWriter, *http.Request, usecase.ProductTarget) error

func (a API) consoleProduct(action productAction, metered bool) http.HandlerFunc {
	return a.consoleSpace(func(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
		return action(w, r, usecase.ConsoleProduct(user.ID, user.AccountID, r.PathValue("control_space_id")))
	}, metered)
}

func (a API) serviceProduct(action productAction) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if a.Service.Spaces == nil {
			httpserver.WriteError(w, 404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
			return
		}
		target, err := a.Service.ServiceProduct(r.Context(), identity.Bearer(r.Header.Get("Authorization")), r.PathValue("control_space_id"))
		if err == nil {
			err = action(w, r, target)
		}
		if err != nil {
			writeServiceProductError(w, err)
		}
	}
}

func queryObject(r *http.Request) object {
	values := r.URL.Query()
	raw := make(object, len(values))
	for k := range values {
		raw[k] = values.Get(k)
	}
	return raw
}

func (a API) productRead(operation, resource, query, reply string) productAction {
	return func(w http.ResponseWriter, r *http.Request, target usecase.ProductTarget) error {
		if !decimalPath(r, "revision") {
			return domain.SpaceRejection(404)
		}
		params, err := usecase.ProductQuery(query, queryObject(r))
		if err != nil {
			return err
		}
		switch operation {
		case "listDocuments", "listDocumentRevisions", "listDocumentChunks", "listTraces":
			// Console validates the requested limit, but the engine chooses
			// its page size. The public Service API forwards both fields.
			if target.Channel == "interactive" {
				delete(params, "limit")
			}
		case "getQualityReplay":
			if id, ok := params["evidence_item_id"]; ok {
				parsed, err := uuid.Parse(id)
				if err != nil {
					return domain.ErrProductRequest
				}
				params = map[string]string{"evidenceItemId": parsed.String()}
			}
		case "resolveDocumentReference":
			params = map[string]string{"documentAssetId": params["document_asset_id"], "documentAssetVersion": params["document_asset_version"]}
		case "listBackgroundTasks":
			if ids, ok := params["task_ids"]; ok {
				params["taskIds"] = ids
				delete(params, "task_ids")
			}
		}
		out, err := a.Service.ReadProduct(r.Context(), target, operation, r.PathValue(resource), domain.ProductCall{Query: params, Path: productSelectors(r, resource)}, reply)
		return respond(w, 200, out, err)
	}
}

func (a API) registerSourceReads(mux *http.ServeMux) {
	for _, route := range []struct{ path, operation, key, query, reply string }{
		{"/source-providers", "listSourceProviders", "", "", "SourceProviderListResponse"},
		{"/source-connections", "listSourceConnections", "", "SourceConnectionListQuery", "SourceConnectionListResponse"},
		{"/sources/{source_id}", "getSource", "source_id", "", "SourceResponse"},
		{"/sources/{source_id}/files", "listSourceFiles", "source_id", "SourceFilesQuery", "SourceFilesResponse"},
		{"/sources/{source_id}/pages", "listSourcePages", "source_id", "SourcePagesQuery", "SourcePagesResponse"},
		{"/sources/{source_id}/sync-policy", "getSourceSyncPolicy", "source_id", "", "SourceSyncPolicyResponse"},
		{"/source-workflows/{run_id}", "getSourceWorkflow", "run_id", "", "SourceWorkflowResponse"},
		{"/source-workflows/{run_id}/pages", "listCrawlPreviewPages", "run_id", "CrawlPreviewPageListQuery", "CrawlPreviewPageListResponse"},
	} {
		read := a.productRead(route.operation, route.key, route.query, route.reply)
		mux.HandleFunc("GET "+productSpace+route.path, a.consoleProduct(read, false))
		mux.HandleFunc("GET "+serviceSpace+route.path, a.serviceProduct(read))
	}
	mux.HandleFunc("GET "+productSpace+"/sources", a.consoleProduct(a.productRead("listSources", "", "SourceListQuery", "SourceListResponse"), false))
	mux.HandleFunc("GET "+serviceSpace+"/sources", a.serviceProduct(a.productRead("listSources", "", "CursorQuery", "SourceListResponse")))
	mux.HandleFunc("GET "+serviceSpace+"/source-workflows", a.serviceProduct(a.productRead("listSourceWorkflows", "", "SourceWorkflowListQuery", "SourceWorkflowListResponse")))
}

func (a API) productWrite(resource string, status int, cmd usecase.ProductWrite) productAction {
	return func(w http.ResponseWriter, r *http.Request, target usecase.ProductTarget) error {
		if !decimalPath(r, "part_number") {
			return domain.SpaceRejection(404)
		}
		var body domain.Object
		var err error
		if cmd.Input != "" {
			body, err = productBody(w, r)
			if err != nil {
				return err
			}
		}
		call := domain.ProductCall{Path: productSelectors(r, resource)}
		if cmd.Operation == "deleteMetadataField" {
			call.Query, err = usecase.ProductQuery("MetadataFieldDeleteQuery", queryObject(r))
			if err != nil {
				return err
			}
		}
		write := cmd
		key := r.Header.Get("Idempotency-Key")
		if target.Channel == "service" && (cmd.Operation == "reindexDocuments" && key != "" || cmd.Operation == "createResearchTask" && r.Header.Values("Idempotency-Key") != nil) {
			write.Idempotent = true
		}
		if write.Idempotent {
			call.Idempotency = key
		}
		out, err := a.Service.WriteProduct(r.Context(), target, write, r.PathValue(resource), body, call)
		return respond(w, status, out, err)
	}
}

// Only secondary identifiers belong in Path. Primary resources are taken
// from the signed grant by the remote adapter.
func productSelectors(r *http.Request, primary string) map[string]string {
	if id := r.PathValue("migration_id"); id != "" {
		return map[string]string{"migrationId": id}
	}
	if id := r.PathValue("finding_id"); id != "" {
		return map[string]string{"findingId": id}
	}
	if id := r.PathValue("question_id"); id != "" {
		return map[string]string{"questionId": id}
	}
	if id := r.PathValue("bad_case_id"); id != "" {
		return map[string]string{"badCaseId": id}
	}
	if id := r.PathValue("run_id"); id != "" && primary != "run_id" {
		return map[string]string{"runId": id}
	}
	if n := r.PathValue("part_number"); n != "" {
		return map[string]string{"partNumber": n}
	}
	if rev := r.PathValue("revision"); rev != "" {
		path := map[string]string{"revision": rev}
		if chunk := r.PathValue("chunk_id"); chunk != "" {
			path["chunkId"] = chunk
		}
		return path
	}
	if doc := r.PathValue("document_id"); doc != "" && r.PathValue("task_id") != "" {
		return map[string]string{"documentId": doc}
	}
	if kind := r.PathValue("task_kind"); kind != "" {
		return map[string]string{"taskKind": kind}
	}
	if id := r.PathValue("field_id"); id != "" {
		return map[string]string{"fieldId": id}
	}
	if id := r.PathValue("connection_id"); id != "" {
		return map[string]string{"connectionId": id}
	}
	return nil
}
func (a API) registerSpaceTasks(mux *http.ServeMux) {
	const path = "/background-tasks"
	list := a.productRead("listBackgroundTasks", "", "BackgroundTaskListQuery", "BackgroundTaskListResponse")
	mux.HandleFunc("GET "+productSpace+path, a.consoleProduct(list, false))
	mux.HandleFunc("GET "+serviceSpace+path, a.serviceProduct(list))
	for _, action := range []string{"cancel", "retry"} {
		cmd := usecase.ProductWrite{Operation: action + "BackgroundTask", Reply: "BackgroundTaskResponse"}
		mux.HandleFunc("POST "+productSpace+path+"/{task_kind}/{task_id}/"+action, a.consoleProduct(a.productWrite("task_id", 200, cmd), true))
	}
}

// Werkzeug's integer route converter accepts unsigned decimal paths.
func decimalPath(r *http.Request, key string) bool {
	v := r.PathValue(key)
	if v == "" {
		return true
	}
	if strings.Trim(v, "0123456789") != "" {
		return false
	}
	n := strings.TrimLeft(v, "0")
	if n == "" {
		n = "0"
	}
	r.SetPathValue(key, n)
	return true
}
