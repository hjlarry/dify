package transport

import (
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) datasetInfo(mux *http.ServeMux) {
	for _, suffix := range []string{"/use-check", "/related-apps"} {
		a.handle(mux, "GET", console+"/{dataset}"+suffix, "dataset_readonly", false, a.related)
	}
	a.handle(mux, "GET", console+"/{dataset}/queries", "dataset_readonly", false, a.history)
	a.handle(mux, "GET", console+"/api-base-info", "", false, a.base)
	for _, suffix := range []string{"/retrieval-setting", "/retrieval-setting/{store}"} {
		a.handle(mux, "GET", console+suffix, "", false, a.methods)
	}
}

func (a API) history(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	f, err := pageFilter(r, 20, 100)
	if err != nil {
		return err
	}
	items, err := a.Service.Store.History(r.Context(), s, f)
	return respond(w, 200, items, err)
}
func (a API) related(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	apps, err := a.Service.Store.RelatedApps(r.Context(), s)
	if strings.HasSuffix(r.URL.Path, "/use-check") {
		return respond(w, 200, object{"is_using": len(apps) > 0}, err)
	}
	return respond(w, 200, object{"total": len(apps), "data": apps}, err)
}
func (a API) base(w http.ResponseWriter, r *http.Request, _ domain.Scope) error {
	base := strings.TrimSpace(a.Service.Auth.Config.ServiceAPIURL)
	if base == "" {
		base = httpserver.RequestOrigin(r)
	}
	u, err := url.Parse(base)
	if err != nil {
		return err
	}
	u.Path = strings.TrimRight(strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1"), "/") + "/v1"
	return respond(w, 200, object{"api_base_url": u.String()}, nil)
}
func (a API) methods(w http.ResponseWriter, r *http.Request, _ domain.Scope) error {
	typ := r.PathValue("store")
	mock := typ != ""
	if !mock {
		typ = os.Getenv("VECTOR_STORE")
	}
	full := true
	switch typ {
	case "":
		return domain.Invalid("Vector store type is not configured.")
	case "relyt", "chroma", "pgvecto-rs", "vikingdb", "upstash":
		full = false
	case "milvus":
		full = !mock
	case "tidb_vector":
		full, _ = strconv.ParseBool(os.Getenv("TIDB_VECTOR_ENABLE_FULLTEXT_SEARCH"))
	case "qdrant", "weaviate", "opensearch", "analyticdb", "myscale", "oracle", "elasticsearch", "elasticsearch-ja", "pgvector", "vastbase", "tidb_on_qdrant", "lindorm", "couchbase", "opengauss", "oceanbase", "seekdb", "tablestore", "huawei_cloud", "tencent", "matrixone", "clickzetta", "baidu", "alibabacloud_mysql", "iris", "hologres":
	default:
		return domain.Invalid("Unsupported vector db type " + typ + ".")
	}
	methods := []string{"semantic_search"}
	if full {
		methods = append(methods, "full_text_search", "hybrid_search")
	}
	return respond(w, 200, object{"retrieval_method": methods}, nil)
}
