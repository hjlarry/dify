package transport

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) appNetwork(w http.ResponseWriter, r *http.Request) {
	app, err := uuid.Parse(r.PathValue("app_id"))
	if err != nil {
		httpserver.WriteError(w, 404, "not_found", "Not Found")
		return
	}
	op := usecase.NetworkRead
	if r.Method == http.MethodPut {
		op = usecase.NetworkAppWrite
	} else if strings.HasSuffix(r.URL.Path, "/status") {
		op = usecase.NetworkAppStatus
	}
	target, ok := c.networkTarget(w, r, op)
	if !ok {
		return
	}
	target.App = app.String()
	if op == usecase.NetworkAppStatus {
		status, err := c.Auth.NetworkCoverage(r.Context(), target)
		respond(w, status, networkError(err))
		return
	}
	var edit *commercial.NetworkBindingEdit
	if op == usecase.NetworkAppWrite {
		edit = bindingEdit(w, r)
		if edit == nil {
			return
		}
	}
	view, err := c.Auth.AppPolicy(r.Context(), target, edit)
	if err != nil {
		WriteError(w, networkError(err))
		return
	}
	data := map[string]any{"binding": view.Binding, "effective_enabled": view.Effective, "available_access_points": view.Available}
	if edit == nil {
		data["tenant_id"], data["app_id"], data["entitled"] = target.Tenant, target.App, view.Entitled
	}
	httpserver.WriteJSON(w, 200, data)
}

func bindingEdit(w http.ResponseWriter, r *http.Request) *commercial.NetworkBindingEdit {
	b, ok := httpserver.ReadOpenBody(w, r, "AppNetworkAccessGroupUpdatePayload", bodyLimit)
	if !ok {
		return nil
	}
	take := func(names ...string) any {
		for _, name := range names {
			if v, ok := b.Take(name, false); ok {
				return v
			}
		}
		b.Reject(names[0], "missing", "Field required")
		return nil
	}
	enabled := b.Bool("enabled", true)
	raw := take("group_id", "groupId", "policy_id", "policyId")
	var group *string
	if raw != nil {
		value, _ := raw.(string)
		id, err := uuid.Parse(value)
		if err != nil {
			b.Reject("group_id", "uuid_parsing", "Invalid group ID.")
		} else {
			v := id.String()
			group = &v
		}
	}
	values, ok := take("access_points", "accessPoints").([]any)
	points := []string{}
	if !ok || len(values) > 4 {
		b.Reject("access_points", "value_error", "Invalid access points.")
	}
	for _, v := range values {
		point, _ := v.(string)
		if (point != "webapp" && point != "service_api" && point != "mcp" && point != "trigger") || slices.Contains(points, point) {
			b.Reject("access_points", "value_error", "Invalid or duplicate access point.")
			break
		}
		points = append(points, point)
	}
	version, err := httpserver.OpenInteger(fmt.Sprint(take("expected_version")))
	if err != nil || version < 0 {
		b.Reject("expected_version", "value_error", "Invalid expected version.")
	}
	if enabled != nil && *enabled && (group == nil || len(points) == 0) {
		b.Reject("enabled", "value_error", "An enabled policy requires a group and access points.")
	}
	if !b.ValidFields(w) {
		return nil
	}
	return &commercial.NetworkBindingEdit{Enabled: *enabled, Group: group, Points: points, Version: int64(version)}
}
