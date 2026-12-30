package transport

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (a API) avatar(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	missing := func() { writeError(w, identity.ErrAvatarNotFound) }
	account, err := uuid.Parse(r.PathValue("owner"))
	if err != nil {
		missing()
		return
	}
	id, err := uuid.Parse(r.PathValue("file"))
	if err != nil {
		missing()
		return
	}
	auth := a.Service.Auth
	token := identity.Bearer(r.Header.Get("Authorization"))
	if c, err := r.Cookie(auth.Config.CookieName("access_token")); err == nil && c.Value != "" {
		token = c.Value
	}
	tenant, err := auth.AssignedAvatar(r.Context(), token, account.String(), id.String())
	if err != nil {
		writeError(w, err)
		return
	}
	files := a.Service.Files
	u, err := files.Store.Upload(r.Context(), tenant, id.String())
	if err != nil {
		if errors.Is(err, domain.ErrFile) {
			missing()
		} else {
			writeError(w, err)
		}
		return
	}
	headers := make(http.Header)
	fileHeaders(headers, u, false)
	if !u.Readable() || u.Role != "account" || u.Actor != account.String() || !identity.RasterAvatar(strings.ToLower(u.Extension), strings.ToLower(u.Media), true) || headers.Get("Content-Security-Policy") != "" {
		missing()
		return
	}
	etag := strconv.Quote(id.String())
	// A HEAD or an authenticated cache hit needs only the validated metadata.
	cached := avatarCached(r.Header.Values("If-None-Match"), etag)
	var data []byte
	if !cached && r.Method != http.MethodHead {
		data, err = files.Bytes(r.Context(), u)
		if err != nil {
			missing()
			return
		}
	}
	h.Set("Cache-Control", "private, max-age=300, must-revalidate")
	h.Set("ETag", etag)
	if cached {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Length", strconv.FormatInt(u.Size, 10))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", headers.Get("Content-Type"))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(data)
}

func avatarCached(lines []string, etag string) bool {
	for _, line := range lines {
		for tag := range strings.SplitSeq(line, ",") {
			tag = strings.TrimSpace(tag)
			if tag == "*" || strings.TrimPrefix(tag, "W/") == etag {
				return true
			}
		}
	}
	return false
}
