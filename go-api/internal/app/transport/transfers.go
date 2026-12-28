package transport

import (
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) transfers(mux *http.ServeMux) {
	const scene = "app_import_export_dsl"
	a.handle(mux, "GET", "/apps/{app}/export", scene, false, a.export)
	a.handle(mux, "POST", "/apps/{app}/copy", "app_create_and_management", false, a.copyApp)
	a.handle(mux, "POST", "/apps/imports", scene, false, a.importApp)
	// ServeMux can't distinguish a UUID from the literal "imports". Keep
	// /apps/imports/{app}/... in a separate mux so it cannot conflict with
	// /apps/{app}/workflow-runs/{run_id} and other per-app routes.
	imports := http.NewServeMux()
	a.handle(imports, "POST", "/apps/imports/{id}/confirm", scene, false, a.confirm)
	a.handle(imports, "GET", "/apps/imports/{app}/check-dependencies", "", false, a.dependencies)
	mux.Handle(prefix+"/apps/", imports)
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func (a API) export(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	q := r.URL.Query()
	format := q.Get("format")
	if format != "" && format != "yaml" && format != "ifpkg" {
		return domain.ErrInvalid
	}
	if q.Get("version_id") != "" {
		return domain.Invalid("version_id is only available for Agent Apps")
	}
	secret := false
	if v := q.Get("include_secret"); v != "" {
		var err error
		if secret, err = strconv.ParseBool(v); err != nil {
			return domain.ErrInvalid
		}
	}
	name, b, err := a.Service.Export(r.Context(), s, q.Get("workflow_id"), secret)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	if format == "yaml" {
		httpserver.WriteJSON(w, 200, domain.View{"data": string(b)})
		return nil
	}
	payload, err := dsl.Pack(b)
	if err != nil {
		return err
	}
	slug := strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if len(slug) > 80 {
		slug = slug[:80]
	}
	if slug == "" {
		slug = "app"
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": slug + ".ifpkg"}))
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	_, _ = w.Write(payload)
	return nil
}

func writeImport(w http.ResponseWriter, result domain.ImportResult, err error) error {
	if err != nil {
		return err
	}
	status := 200
	switch result.Status {
	case "failed":
		status = 400
	case "pending":
		status = 202
	}
	httpserver.WriteJSON(w, status, result)
	return nil
}

func (a API) importApp(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	var src usecase.Source
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media == "multipart/form-data" {
		r.Body = http.MaxBytesReader(w, r.Body, bodyLimit)
		if err := r.ParseMultipartForm(bodyLimit); err != nil {
			return domain.ErrInvalid
		}
		defer r.MultipartForm.RemoveAll()
		f, info, err := r.FormFile("file")
		if err != nil {
			return domain.Invalid("App package file is required")
		}
		defer f.Close()
		if !strings.HasSuffix(strings.ToLower(info.Filename), ".ifpkg") {
			return domain.Invalid("App package file must use the .ifpkg extension")
		}
		src.Package, err = io.ReadAll(f)
		if err != nil {
			return domain.ErrInvalid
		}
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
	input.Target, input.ListMode = "", ""
	_, raw, err := a.Service.Export(r.Context(), s, "", true)
	if err != nil {
		return err
	}
	s.App = ""
	result, err := a.Service.Import(r.Context(), s, usecase.Source{ImportOptions: input, Mode: "yaml-content", YAML: string(raw)})
	if err != nil || result.AppID == nil {
		return writeImport(w, result, err)
	}
	s.App = *result.AppID
	return a.writeDetail(w, r, s, 201)
}

func (a API) dependencies(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	if _, err := a.Service.Detail(r.Context(), s); err != nil {
		return err
	}
	list, err := a.Service.Apps.Dependencies(r.Context(), s)
	if err != nil {
		return err
	}
	if len(list) > 0 {
		list, err = a.Service.Plugins.MissingPlugins(r.Context(), s.Tenant, list)
		if err != nil {
			return err
		}
	}
	httpserver.WriteJSON(w, 200, domain.View{"leaked_dependencies": list})
	return nil
}
