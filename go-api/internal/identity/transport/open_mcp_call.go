package transport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

type operationResponse struct {
	header  http.Header
	status  int
	body    bytes.Buffer
	name    string
	path    map[string]string
	matched bool
}

func (out *operationResponse) Header() http.Header { return out.header }
func (out *operationResponse) WriteHeader(status int) {
	if out.status == 0 {
		out.status = status
	}
}
func (out *operationResponse) Write(p []byte) (int, error) {
	out.WriteHeader(http.StatusOK)
	return out.body.Write(p)
}

// The router has already decoded wildcards and stripped any action suffix.
// Demand the very same operation AND all its original path values before
// running the ordinary authenticated handler.
func checkedOperation(name string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out := w.(*operationResponse)
		if name != out.name {
			return
		}
		for k, v := range out.path {
			if v == "" || r.PathValue(k) != v {
				return
			}
		}
		out.matched = true
		next(w, r)
	}
}

var placeholderName = regexp.MustCompile(`\{(\w+)\}`)

func (op openOperation) subrequest(parent *http.Request, input map[string]any, fingerprint string) (*http.Request, map[string]string, error) {
	fields := map[string]any{}
	path := map[string]string{}
	query := url.Values{}
	headers := http.Header{}
	for _, key := range []string{"Authorization", "X-Trace-Id"} {
		if value := parent.Header.Get(key); value != "" {
			headers.Set(key, value)
		}
	}
	headers.Set(catalogHeader, fingerprint)
	headers.Set("Accept", "application/json")
	headers.Set("X-Dify-Stream-Result", "job")
	headers.Set("X-Dify-File-Result", "transfer")
	hasBody := op.Method != "GET" && op.Method != "DELETE"
	for k, v := range input {
		if op.Kind == "sse" && (k == "wait_seconds" || k == "idempotency_key") {
			if v == nil {
				continue
			}
			value, ok := v.(string)
			if !ok {
				raw, _ := json.Marshal(v)
				value = string(raw)
			}
			if strings.IndexFunc(value, func(ch rune) bool { return ch < 32 || ch > 126 }) >= 0 {
				return nil, nil, fmt.Errorf("%s: use printable ASCII text", k)
			}
			header := "X-Dify-Job-Wait-Seconds"
			if k == "idempotency_key" {
				header = "Idempotency-Key"
			}
			headers.Set(header, value)
			continue
		}
		bind := op.Bind[k]
		switch {
		case bind == "path":
			if text, ok := v.(string); ok {
				path[k] = text
			}
		case bind == "query" || bind == "" && !hasBody:
			items, ok := v.([]any)
			if !ok {
				items = []any{v}
			}
			for _, item := range items {
				if item == nil {
					continue
				}
				text := fmt.Sprint(item)
				if flag, ok := item.(bool); ok {
					if flag {
						text = "True"
					} else {
						text = "False"
					}
				}
				query.Add(k, text)
			}
		default:
			fields[k] = v
		}
	}
	var invalid error
	resolved := placeholderName.ReplaceAllStringFunc(op.Path, func(raw string) string {
		key := raw[1 : len(raw)-1]
		text, ok := path[key]
		if invalid == nil {
			if !ok {
				invalid = fmt.Errorf("%s: expected a string", key)
			} else if strings.ContainsAny(text, "?#") {
				invalid = fmt.Errorf("%s: may not contain '?' or '#'", key)
			}
		}
		return text
	})
	if invalid != nil {
		return nil, nil, invalid
	}
	var body io.Reader
	if hasBody {
		raw, err := json.Marshal(fields)
		if err != nil {
			return nil, nil, err
		}
		body = bytes.NewReader(raw)
		headers.Set("Content-Type", "application/json")
	}
	u := url.URL{Path: resolved, RawQuery: query.Encode()}
	req, err := http.NewRequestWithContext(parent.Context(), op.Method, u.RequestURI(), body)
	if err != nil {
		return nil, nil, err
	}
	req.RequestURI = u.RequestURI()
	req.Host, req.TLS, req.RemoteAddr = parent.Host, parent.TLS, parent.RemoteAddr
	req.Header = headers
	return req, path, nil
}

func (o *OpenAPI) invokeOperation(r *http.Request, name string, input map[string]any) (*operationResponse, string) {
	req, path, err := o.ops[name].subrequest(r, input, o.fingerprint)
	if err != nil {
		return nil, "Nothing ran: the input is not usable (" + err.Error() + ")."
	}
	out := &operationResponse{header: http.Header{}, name: name, path: path}
	o.operations.ServeHTTP(out, req)
	if !out.matched {
		return nil, "Nothing ran: the input does not address this operation."
	}
	return out, ""
}
