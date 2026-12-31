package transport

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) imports(mux *http.ServeMux) {
	a.handle(mux, "POST", console+"/init", "dataset_create_and_management", false, a.consoleStorage(false, a.addDocuments))
	a.handle(mux, "POST", console+docs, "dataset_use", false, a.consoleStorage(false, a.addDocuments))
	a.handle(mux, "POST", console+doc+"/rename", "dataset_edit", false, a.rename)
	for _, mode := range []string{"by-text", "by-file"} {
		for _, suffix := range []string{"-" + mode, "_" + strings.ReplaceAll(mode, "-", "_")} {
			a.handle(mux, "POST", service+"/{dataset}/document/create"+suffix, "", false, a.addDocuments)
			a.handle(mux, "POST", service+doc+"/update"+suffix, "", false, a.addDocuments)
		}
	}
	a.handle(mux, "PATCH", service+doc, "", false, a.addDocuments)
}
func (a API) rename(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	body, ok := httpserver.ReadModel(w, r, "DocumentRenamePayload", maxBody)
	if !ok {
		return nil
	}
	name := body.String("name", true, 0)
	if !body.ValidModel(w) {
		return nil
	}
	result, err := a.Service.Store.Rename(r.Context(), s, r.PathValue("document"), *name)
	return respond(w, 200, result, err)
}

func (a API) addDocuments(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	id := r.PathValue("document")
	var d domain.DocumentWrite
	if !s.Service() {
		if !httpserver.DecodeJSON(w, r, &d, maxBody) {
			return nil
		}
	} else if strings.HasSuffix(r.URL.Path, "text") {
		if !httpserver.DecodeJSON(w, r, &d, maxBody) {
			return nil
		}
		d.Source = nil
		if id == "" && d.Text == nil {
			return domain.Invalid("Text is required.")
		}
		if d.Text != nil {
			if d.Name == "" {
				return domain.Invalid("name is required when text is provided")
			}
			d.Input = &domain.FileInput{Text: true, Name: d.Name, Data: []byte(*d.Text)}
		} else if d.Name != "" && d.Rule == nil && d.Form == "" && d.Language == "" && d.Retrieval == nil {
			row, err := a.Service.Store.Rename(r.Context(), s, id, d.Name)
			return respond(w, 200, object{"document": row, "batch": ""}, err)
		}
	} else {
		file, fields, err := multipartInput(w, r, int64(a.Service.Files.Limits.Knowledge)<<20)
		if err != nil {
			return err
		}
		if file == nil && id == "" {
			return domain.ErrNoFile
		}
		if raw, ok := fields["data"]; ok {
			if !strings.HasPrefix(strings.TrimSpace(raw), "{") || json.Unmarshal([]byte(raw), &d) != nil {
				return domain.Invalid("data must be a JSON object.")
			}
		}
		d.Input, d.Source = file, nil
	}
	if id != "" {
		d.Original = id
	}
	result, err := a.Service.Import(r.Context(), s, d)
	return respond(w, 200, result, err)
}
