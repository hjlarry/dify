package transport

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) RegisterQueryImages(mux *http.ServeMux, key string) {
	mux.HandleFunc("GET /inner/api/knowledge-fs/query-image", httpserver.PluginInner(key, a.queryImage))
}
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
		httpserver.WriteError(w, 400, "knowledge_fs_object_storage_invalid_request", "KnowledgeFS object storage request is invalid.")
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
