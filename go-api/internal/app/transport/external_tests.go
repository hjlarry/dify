package transport

import (
	"io"
	"net/http"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) externalTests(mux *http.ServeMux) {
	const path = "/external-agents/{agent}"
	a.handle(mux, "POST", path+"/tests", "", false, a.startExternalTest)
	a.handle(mux, "GET", path+"/tests/{invocation}", "", false, a.readExternalTest)
	a.handle(mux, "POST", path+"/tests/{invocation}/cancel", "", false, a.cancelExternalTest)
	a.handle(mux, "POST", path+"/test-files", "", false, a.uploadExternalTest)
	a.handle(mux, "POST", path+"/test-files/paste-link", "", false, a.pasteExternalTest)
	a.handle(mux, "GET", path+"/test-files/{lease}/access", "", false, a.linkExternalTest)
	a.handle(mux, "GET", path+"/tests/{invocation}/files/{file}/access", "", false, a.linkExternalTest)
	a.handle(mux, "DELETE", path+"/test-files/{lease}", "", false, a.releaseExternalTest)
	a.handle(mux, "POST", "/external-agent-tests/leave-page", "", false, a.leaveExternalTest)
}

func (a API) startExternalTest(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	cfg := a.Service.Auth.Config.ExternalAgents
	if !cfg.Enabled {
		return domain.ErrExternalDisabled
	}
	if _, err := a.Service.ExternalAccess(r.Context(), sc, false, false); err != nil {
		return err
	}
	in := domain.ExternalTest{Policy: domain.DefaultExternalPolicy()}
	if err := externalPayload(w, r, &in); err != nil {
		return err
	}
	if len(in.Leases) > cfg.Limits.Files.Count {
		return domain.ErrExternalPageLimit
	}
	run, err := domain.NewExternalTest(sc, in, cfg.Limits.Budget)
	if err != nil {
		return err
	}
	value, err := a.Service.Apps.StartExternal(r.Context(), run)
	if err != nil {
		return err
	}
	result, err := a.Service.ExternalResult(r.Context(), sc, value.ID)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 202, result)
	return nil
}

func (a API) readExternalTest(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	result, err := a.Service.ExternalResult(r.Context(), sc, r.PathValue("invocation"))
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}

func (a API) cancelExternalTest(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	if _, _, err := a.Service.ExternalDetail(r.Context(), sc); err != nil {
		return err
	}
	if err := a.Service.Apps.CancelExternal(r.Context(), sc, r.PathValue("invocation"), "overview_test", "user", a.Service.Auth.Config.ExternalAgents.Limits.CancelWindow); err != nil {
		return err
	}
	httpserver.WriteJSON(w, 202, domain.View{"result": "requested"})
	return nil
}

func (a API) uploadExternalTest(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	cfg := a.Service.Auth.Config.ExternalAgents
	if !cfg.Enabled {
		return domain.ErrExternalDisabled
	}
	if _, err := a.Service.ExternalAccess(r.Context(), sc, false, false); err != nil {
		return err
	}
	limits := cfg.Limits.Files
	maximum := int64(min(max(limits.Document, limits.Image), limits.Total))
	r.Body = http.MaxBytesReader(w, r.Body, maximum+(1<<20))
	if err := r.ParseMultipartForm(maximum + (1 << 20)); err != nil {
		return domain.ErrExternalInput
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["file"]
	if len(r.MultipartForm.File) != 1 || len(files) != 1 {
		return domain.ErrExternalInput
	}
	file := files[0]
	f, err := file.Open()
	if err != nil {
		return domain.ErrExternalInput
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maximum+1))
	if err != nil || int64(len(data)) > maximum {
		return domain.ErrExternalInput
	}
	result, err := a.Service.ExternalUpload(r.Context(), sc, r.PostForm.Get("page_session_id"), file.Filename, file.Header.Get("Content-Type"), "", data)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 201, result)
	return nil
}

func (a API) pasteExternalTest(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	if !a.Service.Auth.Config.ExternalAgents.Enabled {
		return domain.ErrExternalDisabled
	}
	var payload struct {
		Page     string `json:"page_session_id"`
		URL      string `json:"url"`
		Filename string `json:"filename"`
		Media    string `json:"media_type"`
	}
	if err := externalPayload(w, r, &payload); err != nil || payload.URL == "" {
		return domain.ErrExternalInput
	}
	result, err := a.Service.ExternalUpload(r.Context(), sc, payload.Page, payload.Filename, payload.Media, payload.URL, nil)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 201, result)
	return nil
}

func (a API) linkExternalTest(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	q := r.URL.Query()
	page := q.Get("page_session_id")
	generation, err := strconv.Atoi(q.Get("expected_generation"))
	if err != nil || generation < 1 || !domain.ValidExternalPage(page) {
		return domain.ErrInvalid
	}
	kind, resource := "input", r.PathValue("lease")
	if resource == "" {
		kind, resource = "output", r.PathValue("invocation")
	}
	result, err := a.Service.ExternalFileLink(r.Context(), sc, kind, resource, r.PathValue("file"), page, generation)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}

func (a API) releaseExternalTest(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	if _, _, err := a.Service.ExternalDetail(r.Context(), sc); err != nil {
		return err
	}
	if err := a.Service.Apps.ReleaseExternalFile(r.Context(), sc, r.PathValue("lease")); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}

func (a API) leaveExternalTest(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var payload struct {
		Page string `json:"page_session_id"`
	}
	if err := externalPayload(w, r, &payload); err != nil || !domain.ValidExternalPage(payload.Page) {
		return domain.ErrExternalInput
	}
	if err := a.Service.Apps.LeaveExternalPage(r.Context(), sc, payload.Page); err != nil {
		return err
	}
	httpserver.WriteJSON(w, 202, domain.View{"result": "success"})
	return nil
}
