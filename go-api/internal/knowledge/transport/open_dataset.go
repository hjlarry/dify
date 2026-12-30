package transport

import (
	"net/http"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) registerOpenKnowledge(handle func(string, identity.OpenPolicy, func(http.ResponseWriter, *http.Request, identity.OpenCaller))) {
	policy := identity.OpenPolicy{Personal: true, Grant: true, Workspace: true}
	for _, command := range []string{"ls", "tree", "grep", "find", "cat", "stat", "diff"} {
		handle("knowledge_fs."+command, policy, a.openFiles(command))
	}
	handle("get.dataset", policy, a.openKnowledge("", a.openDatasets(false)))
	handle("get.knowledge_base", policy, a.openKnowledge("", a.openDatasets(true)))
	handle("describe.dataset", policy, a.openKnowledge("dataset_readonly", a.openDataset))
	handle("create.dataset", policy, a.openKnowledge("dataset_create_and_management", a.saveOpenDataset))
	handle("set.dataset", policy, a.openKnowledge("dataset_edit", a.saveOpenDataset))
	handle("delete.dataset", policy, a.openKnowledge("dataset_delete", a.deleteOpenDataset))
	handle("get.dataset_document", policy, a.openKnowledge("dataset_readonly", a.openDocuments))
	handle("describe.dataset_document", policy, a.openKnowledge("dataset_readonly", a.openDocument))
	handle("get.dataset_document.indexing_status", policy, a.openKnowledge("dataset_readonly", a.openBatch))
	handle("create.dataset_document", policy, a.openKnowledge("dataset_use", a.openDocumentText))
	handle("set.dataset_document", policy, a.openKnowledge("dataset_use", a.openDocumentText))
	handle("delete.dataset_document", policy, a.openKnowledge("dataset_delete_file", a.deleteOpenDocument))
}

func (a API) openKnowledge(scene string, fn action) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return func(w http.ResponseWriter, r *http.Request, caller identity.OpenCaller) {
		ctx := identity.WithConsole(r.Context(), identity.ConsoleSubject{AccountID: caller.Account, Workspace: *caller.Workspace})
		id := r.PathValue("dataset_id")
		if id != "" && uuid.Validate(id) != nil {
			writeError(w, domain.ErrMissing)
			return
		}
		sc, err := a.Service.Console(ctx, id, scene, false)
		sc.OpenAPI = true
		if err == nil && r.Method != "GET" {
			// OpenAPI document writes require an editing role even for a
			// workspace member with ordinary dataset-use permission.
			if !sc.RBAC && sc.Role != "owner" && sc.Role != "admin" && sc.Role != "editor" && sc.Role != "dataset_operator" {
				err = domain.ErrForbidden
			} else {
				err = a.Service.CheckKnowledgeWrite(ctx, sc.Tenant, scene == "dataset_use", false)
			}
		}
		if err == nil {
			err = fn(w, r.WithContext(ctx), sc)
		}
		if err != nil {
			writeError(w, err)
		}
	}
}

func datasetRow(v object, detail, rbac bool) object {
	row := object{}
	for _, key := range []string{"id", "name", "description", "provider", "permission", "indexing_technique", "embedding_model", "embedding_model_provider", "created_at", "updated_at"} {
		row[key] = v[key]
	}
	ext := domain.Child(v["external_knowledge_info"])
	row["external_knowledge_id"], row["external_knowledge_api_id"] = ext["external_knowledge_id"], ext["external_knowledge_api_id"]
	row["retrieval_model"] = v["retrieval_model_dict"]
	if detail {
		row["partial_member_list"] = nil
		if !rbac {
			row["partial_member_list"] = v["partial_member_list"]
		}
	}
	return row
}

func knowledgeBaseRow(v object) object {
	return object{
		"id": v["id"], "name": v["name"], "description": v["description"], "provider": v["provider"], "indexing_technique": v["indexing_technique"],
		"document_count": v["document_count"], "usable": v["embedding_available"] != false,
		"node_data": object{"dataset_ids": []any{v["id"]}, "retrieval_mode": "multiple", "multiple_retrieval_config": object{"top_k": 4, "reranking_enable": false}},
	}
}

func knowledgeListParams(r *http.Request) object {
	params := object{"workspace_id": r.PathValue("workspace_id")}
	if r.PathValue("dataset_id") != "" {
		params["dataset_id"] = r.PathValue("dataset_id")
	}
	if q := r.URL.Query().Get("query"); q != "" {
		params["query"] = q
	}
	return params
}

func (a API) openDatasets(bases bool) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		pg, ok := httpserver.ParseOpenPage(w, r, 20, true, "query")
		if !ok {
			return nil
		}
		page, err := a.Service.List(r.Context(), sc, domain.DatasetFilter{FilterPage: domain.FilterPage{Page: pg.Page, Limit: pg.Limit, Keyword: r.URL.Query().Get("query")}})
		if err != nil {
			return err
		}
		op := "get.dataset"
		if bases {
			op = "get.knowledge_base"
		}
		for i, v := range page.Data {
			if bases {
				page.Data[i] = knowledgeBaseRow(v)
			} else {
				page.Data[i] = datasetRow(v, false, sc.RBAC)
			}
		}
		pg.Write(w, op, knowledgeListParams(r), int(page.Total), page.Data)
		return nil
	}
}

func (a API) openDataset(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	v, err := a.Service.Detail(r.Context(), sc)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, datasetRow(v, true, sc.RBAC))
	return nil
}

func (a API) saveOpenDataset(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	create := r.Method == "POST"
	change, ok := readOpenDataset(w, r, create)
	if !ok {
		return nil
	}
	if sc.RBAC {
		change.Permission, change.Members = "", nil
	} else if create && change.Permission == "partial_members" {
		return identity.Reject(400, "bad_request", "partial_members is not supported when creating a dataset.")
	} else if !create && (change.Permission == "partial_members") != (change.Members != nil) {
		return identity.Reject(400, "bad_request", "partial_member_list must be supplied exactly when permission is partial_members")
	}
	v, err := a.Service.Save(r.Context(), sc, change)
	if err != nil {
		return err
	}
	status := 200
	if create {
		status = 201
	}
	httpserver.WriteJSON(w, status, datasetRow(v, !create, sc.RBAC))
	return nil
}

func (a API) deleteOpenDataset(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	return success(w, a.Service.Store.RemoveDataset(r.Context(), sc))
}
