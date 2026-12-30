package transport

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func networkError(err error) error {
	switch {
	case errors.Is(err, commercial.ErrNetworkResponse):
		return domain.Reject(502, "bad_gateway", "Invalid response from the network access group service.")
	case errors.Is(err, commercial.ErrNetworkInput):
		return domain.Reject(400, "network_access_invalid_input", "Invalid network access group request.")
	case errors.Is(err, commercial.ErrNetworkForbidden):
		return domain.Reject(403, "network_access_forbidden", "Network access groups are not available for this workspace.")
	case errors.Is(err, commercial.ErrNetworkUnentitled):
		return domain.Reject(403, "network_access_not_entitled", "Network access groups are not available for this workspace.")
	case errors.Is(err, commercial.ErrNetworkMissing):
		return domain.Reject(404, "network_access_group_not_found", "Network access group was not found.")
	case errors.Is(err, commercial.ErrNetworkConflict):
		return domain.Reject(409, "network_access_version_conflict", "The network access resource changed. Refresh it and try again.")
	case errors.Is(err, commercial.ErrNetworkName):
		return domain.Reject(409, "network_access_group_name_conflict", "An IP policy with this name already exists.")
	case errors.Is(err, commercial.ErrNetworkBound):
		return domain.Reject(409, "network_access_group_bound", "This IP policy is still used by one or more apps.")
	case errors.Is(err, commercial.ErrNetworkAppMissing):
		return domain.Reject(404, "app_not_found", "App not found.")
	}
	return billingError(err)
}

func (c Console) networkTarget(w http.ResponseWriter, r *http.Request, op usecase.NetworkOperation) (commercial.NetworkTarget, bool) {
	sc, _ := domain.Console(r.Context())
	t := commercial.NetworkTarget{Tenant: sc.ID, Actor: sc.AccountID}
	if group := r.PathValue("group_id"); group != "" {
		id, err := uuid.Parse(group)
		if err != nil {
			WriteError(w, domain.Reject(404, "not_found", "Not Found"))
			return t, false
		}
		t.Group = id.String()
	}
	if err := c.Auth.CheckNetworkAccess(r.Context(), sc, op); err != nil {
		WriteError(w, err)
		return t, false
	}
	return t, true
}

func (c Console) networkGroups(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	op := usecase.NetworkRead
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		op = usecase.NetworkGroupWrite
	}
	target, ok := c.networkTarget(w, r, op)
	if !ok {
		return
	}
	if r.Method == http.MethodDelete {
		version, err := strconv.ParseInt(r.URL.Query().Get("expected_version"), 10, 64)
		if err != nil || version < 1 {
			invalid(w, "Invalid expected version.")
			return
		}
		deleted, err := c.Auth.SaaS.DeleteNetworkGroup(ctx, target, version)
		respond(w, map[string]bool{"deleted": deleted}, networkError(err))
		return
	}
	if op == usecase.NetworkRead && target.Group == "" {
		groups, entitled, err := c.Auth.NetworkGroups(ctx, target)
		respond(w, map[string]any{"tenant_id": target.Tenant, "entitled": entitled, "groups": groups}, networkError(err))
		return
	}
	var edit *commercial.NetworkGroupEdit
	if op == usecase.NetworkGroupWrite {
		edit = networkEdit(w, r)
		if edit == nil {
			return
		}
	}
	group, err := c.Auth.NetworkGroup(ctx, target, edit)
	if err != nil {
		WriteError(w, networkError(err))
		return
	}
	status := http.StatusOK
	if r.Method == http.MethodPost {
		status = http.StatusCreated
	}
	httpserver.WriteJSON(w, status, map[string]any{"group": group})
}

func networkEdit(w http.ResponseWriter, r *http.Request) *commercial.NetworkGroupEdit {
	var f struct {
		Name        string      `json:"name"`
		Description *string     `json:"description"`
		CIDRs       []*string   `json:"allowed_cidrs"`
		Version     json.Number `json:"expected_version"`
	}
	f.Description = new(string)
	if !decodeConsoleForm(w, r, &f) {
		return nil
	}
	if f.Name == "" || utf8.RuneCountInString(f.Name) > 100 || f.Description == nil || utf8.RuneCountInString(*f.Description) > 500 || len(f.CIDRs) < 1 || len(f.CIDRs) > 100 {
		invalid(w, "Invalid network access group.")
		return nil
	}
	edit := commercial.NetworkGroupEdit{Name: f.Name, Description: *f.Description}
	for _, cidr := range f.CIDRs {
		if cidr == nil {
			invalid(w, "Invalid network address.")
			return nil
		}
		edit.CIDRs = append(edit.CIDRs, *cidr)
	}
	if r.Method == http.MethodPut {
		n, err := f.Version.Int64()
		if err != nil || n < 1 {
			invalid(w, "Invalid expected version.")
			return nil
		}
		edit.Version = n
	}
	return &edit
}

func (c Console) networkIP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	t, ok := c.networkTarget(w, r, usecase.NetworkRead)
	if !ok {
		return
	}
	var group commercial.NetworkGroup
	if t.Group != "" {
		var err error
		group, err = c.Auth.SaaS.NetworkGroup(r.Context(), t)
		if err != nil {
			WriteError(w, networkError(err))
			return
		}
	}
	ip := httpserver.ParseTrustedProxies(c.Auth.Config.TrustedProxyCIDRs).ClientIP(r)
	if ip == "" {
		WriteError(w, domain.Reject(503, "service_unavailable", "Current client IP is unavailable."))
		return
	}
	data := map[string]any{"client_ip": ip}
	if t.Group != "" {
		allowed, err := domain.AllowsClientIP(group.CIDRs, ip)
		if err != nil {
			WriteError(w, err)
			return
		}
		data["allowed"], data["policy_version"] = allowed, group.Version
	}
	httpserver.WriteJSON(w, http.StatusOK, data)
}
