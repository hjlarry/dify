package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func openDocumentRow(row object, dataset string) object {
	v := object{"dataset_id": dataset}
	for _, k := range []string{"id", "name", "data_source_type", "display_status", "error", "enabled", "archived", "doc_form", "doc_language", "document_process_rule", "created_at", "updated_at", "completed_at"} {
		v[k] = row[k]
	}
	return v
}

func (a API) openDocument(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	row, err := a.Service.Store.Document(r.Context(), sc, r.PathValue("document_id"), "all")
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, openDocumentRow(row, sc.Dataset))
	return nil
}

func (a API) openDocuments(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	pg, ok := httpserver.ParseOpenPage(w, r, 20, true, "query")
	if !ok {
		return nil
	}
	rows, err := a.Service.Store.Documents(r.Context(), sc, domain.DocumentFilter{FilterPage: domain.FilterPage{Page: pg.Page, Limit: pg.Limit, Keyword: r.URL.Query().Get("query")}})
	if err != nil {
		return err
	}
	for i, row := range rows.Data {
		rows.Data[i] = openDocumentRow(row, sc.Dataset)
	}
	pg.Write(w, "get.dataset_document", knowledgeListParams(r), int(rows.Total), rows.Data)
	return nil
}

func (a API) deleteOpenDocument(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	return success(w, a.Service.Store.ChangeDocuments(r.Context(), sc, domain.DocumentAction{Action: "delete", IDs: []string{r.PathValue("document_id")}, Single: true}))
}

func (a API) openDocumentText(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	id := r.PathValue("document_id")
	model := "DocumentCreateByTextPayload"
	if id != "" {
		model = "DocumentUpdateByTextPayload"
	}
	b, ok := httpserver.ReadOpenBody(w, r, model, maxBody)
	if !ok {
		return nil
	}
	d := domain.DocumentWrite{Original: id, Form: openChoice(b, "doc_form", "text_model", "hierarchical_model", "qa_model"), Rule: openSetting(b, "process_rule")}
	var name *string
	if id == "" {
		name = openNonempty(b, "name", true, 0)
		d.Text = openNonempty(b, "text", true, 0)
		d.Technique = openChoice(b, "indexing_technique", "high_quality", "economy")
		if lang := b.String("doc_language", false, 0); lang != nil {
			d.Language = *lang
		}
		if m := b.String("embedding_model", false, 0); m != nil {
			d.Model = *m
		}
		if m := b.String("embedding_model_provider", false, 0); m != nil {
			d.Provider = *m
		}
		d.Retrieval = openRetrieval(b)
		d.Duplicate = new(bool)
	} else {
		name = b.String("name", false, 0)
		d.Text = b.String("text", false, 0)
		if d.Text != nil && name == nil {
			b.RejectAt(nil, "value_error", "name is required when text is provided")
		}
		if d.Text == nil && (name == nil || *name == "") && d.Rule == nil {
			b.RejectAt(nil, "value_error", "provide at least one of text, name, or process_rule")
		}
	}
	if !b.Valid(w) {
		return nil
	}
	if name != nil {
		d.Name = *name
	}
	if d.Text != nil {
		d.Input = &domain.FileInput{Text: true, Name: d.Name, Data: []byte(*d.Text)}
	}
	result, err := a.Service.Import(r.Context(), sc, d)
	if err != nil {
		return err
	}
	result["document"] = openDocumentRow(domain.Child(result["document"]), sc.Dataset)
	if id != "" {
		delete(result, "batch")
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}

func openBatchStatus(rows []object) (string, any) {
	var firstError any
	counts := map[string]int{}
	for _, v := range rows {
		if firstError == nil && domain.Text(v["error"]) != "" {
			firstError = v["error"]
		}
		status := domain.Text(v["display_status"])
		if status == "archived" || status == "disabled" {
			status = "available"
		}
		counts[status]++
	}
	if counts["error"] > 0 {
		return "error", firstError
	}
	for _, status := range []string{"available", "queuing", "paused"} {
		if len(rows) > 0 && counts[status] == len(rows) {
			return status, firstError
		}
	}
	return "indexing", firstError
}

func (a API) openBatch(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	batch := r.PathValue("batch")
	rows, err := a.Service.Store.Progress(r.Context(), sc, "", batch)
	if err != nil {
		return err
	}
	status, firstError := openBatchStatus(rows)
	httpserver.WriteJSON(w, 200, object{"batch": batch, "documents": rows, "display_status": status, "error": firstError})
	return nil
}
