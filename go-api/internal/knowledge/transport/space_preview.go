package transport

import (
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (a API) registerSourcePreviews(mux *http.ServeMux) {
	const preview = spaceRoot + "/source-provider-preview"
	mux.HandleFunc("POST "+preview, a.consoleSpace(a.sourcePreview, false))
	const path = preview + "/jobs"
	mux.HandleFunc("POST "+path, a.consoleSpace(a.startWebsitePreview, false))
	for _, method := range []string{"GET", "DELETE"} {
		mux.HandleFunc(method+" "+path+"/{job_id}", a.consoleSpace(a.websitePreview, false))
	}
}

func (a API) startWebsitePreview(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	body, err := productBody(w, r)
	if err != nil {
		return err
	}
	result, err := a.Service.StartWebsitePreview(r.Context(), domain.Scope{Tenant: user.ID, Account: user.AccountID}, body)
	return respond(w, 202, result, err)
}

func (a API) websitePreview(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	result, err := a.Service.WebsitePreview(r.Context(), domain.Scope{Tenant: user.ID, Account: user.AccountID}, r.PathValue("job_id"), r.Method == "DELETE")
	return respond(w, 200, result, err)
}

func (a API) sourcePreview(w http.ResponseWriter, r *http.Request, user identity.ConsoleSubject) error {
	raw, err := productBody(w, r)
	if err != nil {
		return err
	}
	out, err := a.Service.PreviewSource(r.Context(), domain.Scope{Tenant: user.ID, Account: user.AccountID}, raw)
	return respond(w, 200, out, err)
}
