package transport

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) openFiles(command string) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return func(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
		tenant, control := c.Workspace.ID, r.PathValue("knowledge_space_id")
		switches, err := a.Service.Auth.OpenKnowledgeSwitches(r.Context(), tenant, c.Account, control)
		switch {
		case err != nil:
			writeFileError(w, err)
			return
		case !switches.WorkspaceEnabled:
			httpserver.WriteJSON(w, 403, object{"status": 403, "code": "agent_access_disabled", "message": "Agent access to knowledge bases is turned off for this workspace.", "hint": "A workspace owner or admin can turn it on in the knowledge settings."})
			return
		case switches.Blocked:
			httpserver.WriteJSON(w, 403, object{"status": 403, "code": "knowledge_base_agent_access_blocked", "message": "Personal agents are turned off for this knowledge base.", "hint": "A manager of the knowledge base can turn them on in its settings."})
			return
		}
		q, ok := readFileQuery(w, r, command)
		if !ok {
			return
		}
		if a.Service.Spaces == nil {
			httpserver.WriteError(w, 404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
			return
		}
		if !switches.Visible {
			writeFileError(w, domain.ErrSpaceDenied)
			return
		}
		reply, err := a.Service.OpenSpaceFiles(r.Context(), tenant, c.Account, control, q)
		if err != nil {
			writeFileError(w, err)
			return
		}
		httpserver.WriteJSON(w, 200, reply)
	}
}

func writeFileError(w http.ResponseWriter, err error) {
	var rejected domain.SpaceRejection
	switch {
	case errors.Is(err, domain.ErrSpaceDenied), errors.Is(err, domain.ErrMissing), errors.Is(err, domain.SpaceRejection(404)):
		httpserver.WriteError(w, 404, "knowledge_fs_resource_not_found", "The Agent Knowledge Base or entry was not found.")
	case errors.Is(err, domain.SpaceRejection(400)):
		httpserver.WriteError(w, 400, "knowledge_fs_invalid_request", "The Agent Knowledge Base request is invalid.")
	case errors.Is(err, domain.SpaceRejection(409)):
		httpserver.WriteError(w, 409, "knowledge_fs_conflict", "The Agent Knowledge Base request conflicts with the current state.")
	case errors.Is(err, domain.SpaceRejection(413)):
		httpserver.WriteError(w, 413, "knowledge_fs_request_too_large", "The Agent Knowledge Base request exceeds the allowed size.")
	case errors.As(err, &rejected):
		httpserver.WriteError(w, 422, "knowledge_fs_request_rejected", "The Agent Knowledge Base request could not be processed.")
	default:
		httpserver.WriteError(w, 503, "knowledge_fs_unavailable", "Agent Knowledge Base is temporarily unavailable.")
	}
}

const filePathPattern = `^/(?:sources|knowledge|evidence|workspaces)(?:/[^/\s]+)*$`

var virtualPath = regexp.MustCompile(`^/(sources|knowledge|evidence|workspaces)(/[^/\s\v\x{85}\pZ]+)*$`)

func readFileQuery(w http.ResponseWriter, r *http.Request, command string) (domain.SpaceFileQuery, bool) {
	f := domain.SpaceFileQuery{Command: command}
	var b *httpserver.OpenBody
	if command == "diff" {
		var ok bool
		b, ok = httpserver.ReadOpenBody(w, r, "KnowledgeFSEntryComparePayload", 1<<20)
		if !ok {
			return f, false
		}
	} else {
		b = httpserver.OpenQuery(r)
	}
	text := func(key string, required bool, max int) string {
		v := openNonempty(b, key, required, max)
		if v == nil {
			return ""
		}
		return *v
	}
	path := func(key string) string {
		v := text(key, true, 4096)
		if v != "" && utf8.RuneCountInString(v) <= 4096 && !virtualPath.MatchString(v) {
			b.Reject(key, "string_pattern_mismatch", "String should match pattern '"+filePathPattern+"'")
		}
		return v
	}
	literal := func(name string, values ...string) string {
		value := b.String(name, false, 0)
		if value == nil {
			return ""
		}
		if !slices.Contains(values, *value) {
			last := len(values) - 1
			b.Reject(name, "literal_error", "Input should be '"+strings.Join(values[:last], "', '")+"' or '"+values[last]+"'")
		}
		return *value
	}
	if command == "diff" {
		f.OldPath, f.NewPath = path("old_path"), path("new_path")
		f.Mode = literal("mode", "line", "word")
		f.Semantic = b.BoolDefault("include_semantic_summary", false)
	} else {
		f.Path = path("path")
	}
	f.Consistency = literal("consistency_class", "path-consistent", "snapshot-consistent", "cache-consistent", "eventual-preview")
	if command != "stat" && command != "diff" {
		fallback := 20
		if command == "cat" {
			fallback = 100
		}
		f.Limit = b.QueryInt("page_size", fallback, 1, 100)
		f.Cursor = text("page_token", false, 8192)
	}
	switch command {
	case "grep":
		if v := b.String("text", true, 0); v != nil {
			f.Text = strings.TrimSpace(*v)
			if f.Text == "" {
				b.Reject("text", "string_too_short", "String should have at least 1 character")
			} else if utf8.RuneCountInString(f.Text) > 4000 {
				b.Reject("text", "string_too_long", "String should have at most 4000 characters")
			}
		}
		f.TimeoutMS = b.QueryInt("timeout_ms", 0, 1, 10000)
	case "tree":
		f.Depth = b.QueryInt("depth", 0, 1, 8)
	case "find":
		f.MetadataKey = text("metadata_key", false, 120)
		f.MetadataValue = text("metadata_value", false, 4000)
		f.NameContains = text("name_contains", false, 240)
		f.ResourceType = literal("resource_type", "source", "document", "node", "artifact", "evidence", "workspace")
	}
	if !b.Valid(w) {
		return f, false
	}
	if (f.MetadataKey == "") != (f.MetadataValue == "") {
		b.RejectAt([]any{}, "value_error", "Value error, metadata_key and metadata_value must be supplied together")
		return f, b.ValidFields(w)
	}
	return f, true
}
