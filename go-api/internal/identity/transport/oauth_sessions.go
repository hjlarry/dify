package transport

import (
	"net/http"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func utcISO(t time.Time) string {
	if t.Nanosecond() == 0 {
		return t.UTC().Format(time.RFC3339)
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000Z")
}

func (o *OpenAPI) openSessions(w http.ResponseWriter, r *http.Request, caller domain.OpenCaller) {
	page, ok := httpserver.ParseOpenPage(w, r, 100, true)
	if !ok {
		return
	}
	rows, total, err := o.Auth.Accounts.OAuthSessions(r.Context(), caller.Account, page.Page, page.Limit)
	if err != nil {
		WriteError(w, err)
		return
	}
	items := make([]map[string]any, len(rows))
	for i, row := range rows {
		var last any
		if row.LastUsedAt != nil {
			last = utcISO(*row.LastUsedAt)
		}
		items[i] = map[string]any{"id": row.ID, "client_id": row.Client, "device_label": row.Device, "prefix": row.Prefix, "created_at": utcISO(row.CreatedAt), "last_used_at": last, "expires_at": utcISO(row.ExpiresAt)}
	}
	page.Write(w, "get.account.session", nil, total, items)
}

func (o *OpenAPI) revokeSession(w http.ResponseWriter, r *http.Request, caller domain.OpenCaller) {
	if err := o.Auth.RevokeOpenSession(r.Context(), caller, r.PathValue("session_id")); err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]string{"status": "revoked"})
}
