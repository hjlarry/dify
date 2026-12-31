package transport

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) transfers(mux *http.ServeMux) {
	const scene = "app_import_export_dsl"
	a.handle(mux, "GET", "/apps/{app}/export", "", false, a.export)
	a.handle(mux, "POST", "/apps/{app}/publish-to-creators-platform", "", false, a.publishToCreators)
	a.handle(mux, "POST", "/apps/{app}/copy", "app_create_and_management", false, a.copyApp)
	a.handle(mux, "POST", "/apps/imports", "", false, a.importApp)
	// ServeMux can't distinguish a UUID from the literal "imports". Keep
	// /apps/imports/{app}/... in a separate mux so it cannot conflict with
	// /apps/{app}/workflow-runs/{run_id} and other per-app routes.
	imports := http.NewServeMux()
	a.handle(imports, "POST", "/apps/imports/{id}/confirm", scene, false, a.confirm)
	a.handle(imports, "GET", "/apps/imports/{app}/check-dependencies", "", false, a.dependencies)
	mux.Handle(prefix+"/apps/", imports)
}

func (a API) export(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc, err := a.Service.AuthorizeExport(r.Context(), sc, false)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	opts := usecase.AppExportOptions{YAML: q.Get("format") == "yaml", WorkflowID: q.Get("workflow_id")}
	if q.Has("format") && !opts.YAML && q.Get("format") != "ifpkg" {
		return domain.ErrInvalid
	}
	if q.Has("version_id") {
		id, err := uuid.Parse(q.Get("version_id"))
		if err != nil || q.Has("workflow_id") {
			return domain.ErrInvalid
		}
		opts.VersionID = id.String()
	}
	if q.Has("include_secret") {
		switch strings.ToLower(q.Get("include_secret")) {
		case "true", "on", "yes", "1", "t", "y":
			opts.IncludeSecret = true
		case "false", "off", "no", "0", "f", "n":
		default:
			return domain.ErrInvalid
		}
	}
	result, err := a.Service.ExportApp(r.Context(), sc, opts)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	if opts.YAML {
		httpserver.WriteJSON(w, 200, domain.View{"data": result.YAML})
		return nil
	}
	defer func() { _ = result.Archive.Close() }()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": result.Filename}))
	w.Header().Set("Content-Length", strconv.FormatInt(result.Size, 10))
	_, _ = io.Copy(w, result.Archive)
	return nil
}

func (a API) publishToCreators(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	target, err := a.Service.PublishToCreators(r.Context(), sc)
	if err == usecase.ErrCreatorsDisabled {
		httpserver.WriteJSON(w, 403, domain.View{"error": err.Error()})
		return nil
	}
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, 200, domain.View{"redirect_url": target})
	return nil
}

func writeImport(w http.ResponseWriter, result domain.ImportResult, err error) error {
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, importStatus(result), result)
	return nil
}

func importStatus(result domain.ImportResult) int {
	switch result.Status {
	case "failed":
		return 400
	case "pending":
		return 202
	}
	return 200
}

func (a API) importApp(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	if err := a.Service.CheckImportRole(r.Context(), s); err != nil {
		return err
	}
	var src usecase.Source
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media == "multipart/form-data" {
		limit := max(bodyLimit, a.Service.PackageLimits.Bytes+1<<20)
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		err := r.ParseMultipartForm(2 << 20)
		if r.MultipartForm != nil {
			defer func() { _ = r.MultipartForm.RemoveAll() }()
		}
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				return identity.Reject(413, "roster_agent_package_too_large", "The Roster Agent package exceeds the size limit.")
			}
			return domain.ErrInvalid
		}
		f, info, err := r.FormFile("file")
		if err != nil {
			return domain.Invalid("App package file is required")
		}
		defer func() { _ = f.Close() }()
		if !strings.HasSuffix(strings.ToLower(info.Filename), ".ifpkg") {
			return domain.Invalid("App package file must use the .ifpkg extension")
		}
		src.Package, src.PackageSize = f, info.Size
		get := r.PostForm.Get
		src.Mode, src.Name, src.Description = "yaml-content", get("name"), get("description")
		src.Target, src.ListMode = get("app_id"), get("list_mode")
		for k, dst := range map[string]**string{"icon": &src.Icon, "icon_type": &src.IconType, "icon_background": &src.Background} {
			if v := get(k); v != "" {
				*dst = &v
			}
		}
	} else if !httpserver.DecodeJSON(w, r, &src, bodyLimit) {
		return nil
	}
	result, err := a.Service.Import(r.Context(), s, src)
	return writeImport(w, result, err)
}

func (a API) confirm(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	result, err := a.Service.Confirm(r.Context(), s, r.PathValue("id"))
	return writeImport(w, result, err)
}

func (a API) copyApp(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var input domain.ImportOptions
	if !httpserver.DecodeJSON(w, r, &input, bodyLimit) {
		return nil
	}
	if input.Name == "" {
		return domain.ErrInvalid
	}
	result, err := a.Service.CopyApp(r.Context(), s, input)
	if err != nil || result.AppID == nil {
		return writeImport(w, result, err)
	}
	s.App = *result.AppID
	return a.writeDetail(w, r, s, 201)
}

func (a API) dependencies(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	list, err := a.Service.MissingDependencies(r.Context(), s)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"leaked_dependencies": list})
	return nil
}
