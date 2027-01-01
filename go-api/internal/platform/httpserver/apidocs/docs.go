// Package apidocs serves the versioned public API descriptions and their UIs.
package apidocs

import (
	"archive/zip"
	"bytes"
	"embed"
	"encoding/json"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed specs/*.json
var releases embed.FS

//go:embed workspace_engine.json
var workspaceEngine []byte

//go:embed swaggerui.zip
var static []byte

var swagger = template.Must(template.New("swagger").Parse(`<!doctype html>
<html lang="en"><head>
<meta charset="utf-8"><title>{{.Title}}</title>
<link rel="stylesheet" href="/swaggerui/droid-sans.css">
<link rel="stylesheet" href="/swaggerui/swagger-ui.css">
<link rel="icon" type="image/png" href="/swaggerui/favicon-32x32.png">
<style>html{box-sizing:border-box;overflow-y:scroll}*,*:before,*:after{box-sizing:inherit}body{margin:0;background:#fafafa}</style>
</head><body><div id="swagger-ui"></div>
<script src="/swaggerui/swagger-ui-bundle.js"></script>
<script src="/swaggerui/swagger-ui-standalone-preset.js"></script>
<script>
window.ui=SwaggerUIBundle({url:{{.URL}},validatorUrl:null,dom_id:"#swagger-ui",
  presets:[SwaggerUIBundle.presets.apis,SwaggerUIStandalonePreset.slice(1)],
  plugins:[SwaggerUIBundle.plugins.DownloadUrl],docExpansion:"none"});
</script></body></html>`))

const redoc = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>ReDoc</title></head>
<body><redoc spec-url="/fastopenapi/openapi.json"></redoc>
<script src="https://cdn.jsdelivr.net/npm/redoc@next/bundles/redoc.standalone.js"></script></body></html>`

func missing(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`<!doctype html><html lang="en"><title>404 Not Found</title><h1>Not Found</h1>
<p>The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.</p></html>`))
}

// Register keeps the six exact 404 roots and the static files independently
// of the documentation switch, as in the original blueprint registrations.
func Register(mux *http.ServeMux, enabled bool, uiPath string, openAPI, dual bool) {
	assets, err := zip.NewReader(bytes.NewReader(static), int64(len(static)))
	if err != nil {
		panic(err)
	}
	mux.HandleFunc("GET /swaggerui/{filename...}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("filename")
		data, err := fs.ReadFile(assets, name)
		if err != nil {
			missing(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	})
	if enabled && (uiPath == "/" || !strings.HasPrefix(uiPath, "/") || path.Clean(uiPath) != uiPath || strings.ContainsAny(uiPath, "{}?# \t\n\r")) {
		panic("SWAGGER_UI_PATH must be an absolute HTTP path below each API prefix")
	}
	for prefix, title := range map[string]string{
		"/api": "Web API", "/v1": "Service API", "/console/api": "Console API", "/mcp": "MCP API", "/inner/api": "Inner API", "/openapi/v1": "OpenAPI", "/files": "Files API", "/fastopenapi": "Dify API (FastOpenAPI PoC)",
	} {
		if prefix == "/openapi/v1" && !openAPI {
			continue
		}
		if prefix != "/v1" && prefix != "/fastopenapi" {
			mux.HandleFunc("GET "+prefix+"/{$}", missing)
		}
		if !enabled {
			continue
		}
		spec := prefix + "/openapi.json"
		file := "specs/" + strings.ReplaceAll(prefix[1:], "/", "_") + ".json"
		var extended []byte
		if dual && prefix == "/console/api" {
			extended = dualConsoleSpec(file)
		}
		mux.HandleFunc("GET "+spec, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if extended != nil {
				http.ServeContent(w, r, file, time.Time{}, bytes.NewReader(extended))
				return
			}
			http.ServeFileFS(w, r, releases, file)
		})
		page := prefix + uiPath
		if prefix == "/fastopenapi" {
			page = prefix + "/docs"
			mux.HandleFunc("GET /fastopenapi/redoc", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(redoc))
			})
		}
		mux.HandleFunc("GET "+page, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = swagger.Execute(w, struct{ Title, URL string }{title, spec})
		})
	}
}

// Keep the reproducible 1.21.1 export intact. The Web generator consumes
// this same additive overlay, including the optional feature properties.
func dualConsoleSpec(file string) []byte {
	base, err := releases.ReadFile(file)
	if err != nil {
		panic(err)
	}
	var document, overlay map[string]any
	if err := json.Unmarshal(base, &document); err != nil {
		panic(err)
	}
	if err := json.Unmarshal(workspaceEngine, &overlay); err != nil {
		panic(err)
	}
	addFields(document, overlay)
	result, err := json.Marshal(document)
	if err != nil {
		panic(err)
	}
	return result
}

func addFields(target, fields map[string]any) {
	for name, field := range fields {
		if existing, ok := target[name]; ok {
			// A conflicting leaf in the two embedded files is a build error.
			addFields(existing.(map[string]any), field.(map[string]any))
		} else {
			target[name] = field
		}
	}
}
