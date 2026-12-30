package transport

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func (a API) queryImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	param := func(name, alias string) string {
		values := append(q[name], q[alias]...)
		if len(values) != 1 {
			return ""
		}
		return values[0]
	}
	tenant, subject, id := param("tenantId", "tenant_id"), param("subjectId", "subject_id"), param("uploadFileId", "upload_file_id")
	grants := r.Header.Values("X-Knowledge-FS-Query-Image-Grant")
	if err != nil || len(q) != 3 || tenant == "" || subject == "" || id == "" || len(grants) > 1 {
		writeError(w, domain.ErrSpaceObjectRequest)
		return
	}
	var grant *string
	if len(grants) == 1 {
		grant = &grants[0]
	}
	image, data, err := a.Service.LoadQueryImage(r.Context(), tenant, subject, id, grant)
	if err != nil {
		writeError(w, err)
		return
	}
	digest := sha256.Sum256(data)
	w.Header().Set("Content-Length", strconv.FormatInt(image.Size, 10))
	w.Header().Set("Content-Type", image.Media)
	w.Header().Set("X-Query-Image-Sha256", hex.EncodeToString(digest[:]))
	w.Header().Set("X-Query-Image-Upload-File-Id", image.Upload)
	_, _ = w.Write(data)
}

func (a API) remoteImage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q, err := url.ParseQuery(r.URL.RawQuery)
	raw := q.Get("url")
	if err != nil || len(q) != 1 || raw == "" || utf8.RuneCountInString(raw) > 8192 {
		writeError(w, domain.ErrSpaceObjectRequest)
		return
	}
	image, err := a.Remote.FetchImage(r.Context(), raw)
	if err != nil {
		writeError(w, err)
		return
	}
	digest := sha256.Sum256(image.Data)
	w.Header().Set("Content-Length", strconv.Itoa(len(image.Data)))
	w.Header().Set("Content-Type", image.Media)
	w.Header().Set("X-Knowledge-FS-Remote-Image-Sha256", hex.EncodeToString(digest[:]))
	_, _ = w.Write(image.Data)
}
