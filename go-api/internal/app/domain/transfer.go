package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

const DSLVersion = "0.7.0"

type WorkflowDocument struct {
	Graph        map[string]any `json:"graph"`
	Features     map[string]any `json:"features"`
	Environment  Variables      `json:"environment_variables"`
	Conversation Variables      `json:"conversation_variables"`
	Pipeline     []any          `json:"rag_pipeline_variables"`
}

type Document struct {
	// PreserveRoster is set only for a same-workspace copy. Public DSL
	// imports cannot opt into retaining local references alongside packages.
	PreserveRoster bool              `json:"-"`
	Files          []PackageFile     `json:"-"`
	Version        string            `json:"version"`
	Kind           string            `json:"kind"`
	App            Metadata          `json:"app"`
	Site           map[string]any    `json:"site,omitempty"`
	Workflow       *WorkflowDocument `json:"workflow,omitempty"`
	Model          map[string]any    `json:"model_config,omitempty"`
	Dependencies   []map[string]any  `json:"dependencies"`
	Agent          map[string]any    `json:"agent,omitempty"`
	Agents         map[string]any    `json:"agent_packages,omitempty"`
}

type ImportOptions struct {
	Name        string  `json:"name,omitempty"`
	Description string  `json:"description,omitempty"`
	IconType    *string `json:"icon_type,omitempty"`
	Icon        *string `json:"icon,omitempty"`
	Background  *string `json:"icon_background,omitempty"`
	Target      string  `json:"app_id,omitempty"`
	ListMode    string  `json:"list_mode,omitempty"`
}

type PendingImport struct {
	CreateID    string                `json:"-"`
	ToolTargets map[string]ToolTarget `json:"-"`
	Files       []PackageFile         `json:"-"`
	Warnings    []View                `json:"warnings,omitempty"`
	ImportOptions
	CopySource string  `json:"copy_source,omitempty"`
	DraftHash  *string `json:"draft_hash,omitempty"`
	Account    string  `json:"account_id"`
	Tenant     string  `json:"tenant_id"`
	Mode       string  `json:"import_mode"`
	Content    string  `json:"yaml_content"`
}

type ImportResult struct {
	LegacyDependencies bool     `json:"-"`
	ID                 string   `json:"id"`
	Status             string   `json:"status"`
	AppID              *string  `json:"app_id"`
	Mode               *string  `json:"app_mode"`
	Keys               []string `json:"permission_keys"`
	Current            string   `json:"current_dsl_version"`
	Version            string   `json:"imported_dsl_version"`
	Error              string   `json:"error"`
	Warnings           []View   `json:"warnings"`
}

func NewImport(id string) ImportResult {
	if id == "" {
		id = uuid.NewString()
	}
	return ImportResult{ID: id, Status: "completed", Keys: []string{}, Current: DSLVersion, Warnings: []View{}}
}

func (r ImportResult) Failed(message string) ImportResult {
	r.Status, r.Error = "failed", message
	return r
}

func (r *ImportResult) CheckVersion(version string, confirmed bool) error {
	var declared any = version
	stated := "The DSL is version " + version
	if version == "" {
		stated = "The DSL has no version, so it was read as 0.1.0"
		declared = nil
		version = "0.1.0"
	}
	r.Version = version
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(strings.ToLower(version)), "v"), ".")
	var release [3]int
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 31)
		if err != nil || i >= len(release) {
			return Invalid("Invalid DSL version")
		}
		release[i] = int(n)
	}
	r.LegacyDependencies = release[0] == 0 && (release[1] == 0 || release[1] == 1 && release[2] <= 5)
	if release[0] > 0 || release[1] > 7 || release[1] == 7 && release[2] > 0 {
		if !confirmed {
			r.Status = "pending"
		}
	} else if release[1] < 7 {
		r.Status = "completed-with-warnings"
		r.Warnings = append(r.Warnings, View{"code": "dsl_version_older", "path": "version", "message": stated + ", older than this server's " + DSLVersion + ". It was imported as is; check the result before publishing.", "details": View{"imported_version": declared, "current_version": DSLVersion}})
	}
	return nil
}

func (o ImportOptions) ValidateTarget(mode string) error {
	if o.Target != "" && uuid.Validate(o.Target) != nil {
		return ErrMissing
	}
	if o.ListMode != "" && o.ListMode != "all" && o.ListMode != mode || o.ListMode == "all" && mode == "agent" {
		return Invalid("App mode does not match this app list.")
	}
	return nil
}
func (d *Document) Prepare(o ImportOptions, tenant string) error {
	m := &d.App
	if err := o.ValidateTarget(m.Mode); err != nil {
		return err
	}
	if o.Name != "" {
		m.Name = o.Name
	}
	if o.Description != "" {
		m.Description = o.Description
	}
	if o.Icon != nil && *o.Icon != "" {
		m.Icon = o.Icon
	}
	if o.IconType != nil && *o.IconType != "" {
		m.IconType = o.IconType
	}
	if o.Background != nil && *o.Background != "" {
		m.IconBackground = o.Background
	}
	m.MaxActive = nil
	if m.IconType == nil || (*m.IconType != "emoji" && *m.IconType != "image") {
		emoji := "emoji"
		m.IconType = &emoji
	}
	if m.IconBackground == nil && o.Target == "" {
		bg := "#FFFFFF"
		m.IconBackground = &bg
	}
	if *m.IconType == "image" && (m.Icon == nil || uuid.Validate(*m.Icon) != nil) {
		m.FallbackIcon()
	}
	if err := m.Validate(true); err != nil {
		return err
	}
	if err := d.validateSite(); err != nil {
		return err
	}
	switch m.Mode {
	case "workflow", "advanced-chat":
		if d.Workflow == nil || d.Workflow.Graph == nil {
			return Invalid("Missing workflow data for workflow/advanced chat app")
		}
		if len(d.Workflow.Pipeline) != 0 {
			return Invalid("Unsupported workflow type.")
		}
		if d.Workflow.Features == nil {
			d.Workflow.Features = map[string]any{}
		}
		delete(d.Workflow.Graph, "viewport")
		for _, data := range d.Workflow.nodes() {
			if data["type"] == "knowledge-retrieval" {
				ids, _ := data["dataset_ids"].([]any)
				clean := []string{}
				for _, v := range ids {
					id := text(v)
					if uuid.Validate(id) != nil {
						id = crypto.DecodeDSLReference(tenant, id)
					}
					if uuid.Validate(id) == nil {
						clean = append(clean, id)
					}
				}
				data["dataset_ids"] = clean
			}
		}
		d.Model = nil
	case "chat", "agent-chat":
		if o.Target != "" {
			return Invalid("Only workflow or advanced chat DSLs can overwrite workflow Apps")
		}
		if len(d.Model) == 0 {
			return Invalid("Missing model_config for chat/agent-chat app")
		}
		d.Workflow = nil
	}
	return nil
}

func (m *Metadata) FallbackIcon() {
	emoji, icon := "emoji", "🤖"
	m.IconType, m.Icon = &emoji, &icon
}

func (w *WorkflowDocument) nodes() []map[string]any {
	nodes, _ := w.Graph["nodes"].([]any)
	out := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		if data := obj(obj(n)["data"]); data != nil {
			out = append(out, data)
		}
	}
	return out
}

func (w *WorkflowDocument) Overwrite(mode string) error {
	if w == nil || mode != "workflow" && mode != "advanced-chat" {
		return Invalid("Only workflow or advanced chat DSLs can overwrite workflow Apps")
	}
	for _, data := range w.nodes() {
		switch data["type"] {
		case "answer":
			if mode == "workflow" {
				return Invalid("Workflow contains node types incompatible with the target App")
			}
		case "end", "trigger-webhook", "trigger-plugin", "trigger-schedule":
			if mode == "advanced-chat" {
				return Invalid("Workflow contains node types incompatible with the target App")
			}
		}
	}
	return nil
}

func (w *WorkflowDocument) Draft() (Draft, error) {
	graph, err := json.Marshal(w.Graph)
	if err != nil {
		return Draft{}, err
	}
	features, err := json.Marshal(w.Features)
	if err != nil {
		return Draft{}, err
	}
	return Draft{Graph: graph, Features: features, Conversation: w.Conversation, Patch: &PatchVariables{Upserts: w.Environment}, ReplaceEnvironment: true}, nil
}

func (d *Document) Portable(tenant string, secrets, encodeDatasets bool) {
	d.Version, d.Kind = DSLVersion, "app"
	if d.Dependencies == nil {
		d.Dependencies = []map[string]any{}
	}
	for _, key := range []string{"created_by", "created_at", "updated_by", "updated_at"} {
		delete(d.Model, key)
	}
	tools, _ := obj(d.Model["agent_mode"])["tools"].([]any)
	for _, tool := range tools {
		delete(obj(tool), "credential_id")
	}
	w := d.Workflow
	if w == nil {
		return
	}
	for i, v := range w.Environment {
		if v.Type == "secret" && !secrets {
			w.Environment[i].Value = ""
		}
	}
	for _, data := range w.nodes() {
		switch data["type"] {
		case "tool":
			if !secrets {
				delete(data, "credential_id")
				delete(data, "test_credential_id")
			}
		case "agent", "agent-v2":
			if !secrets {
				values, _ := obj(obj(data["agent_parameters"])["tools"])["value"].([]any)
				for _, t := range values {
					delete(obj(t), "credential_id")
				}
			}
		case "trigger-webhook":
			data["webhook_url"], data["webhook_debug_url"] = "", ""
		case "trigger-plugin":
			data["subscription_id"] = ""
		case "trigger-schedule":
			data["config"] = View{"mode": "visual", "frequency": "daily", "timezone": "UTC", "visual_config": View{"time": "12:00 AM", "on_minute": 0, "weekdays": []string{"sun"}, "monthly_days": []int{1}}}
		case "knowledge-retrieval":
			if encodeDatasets {
				ids, _ := data["dataset_ids"].([]any)
				for i, v := range ids {
					ids[i] = crypto.EncodeDSLReference(tenant, text(v))
				}
			}
		}
	}
}

var siteFields = map[string]int{
	"title": 255, "description": -1, "icon_type": 255, "icon": 255, "icon_background": 255, "default_language": 255,
	"chat_color_theme": 255, "chat_color_theme_inverted": 0, "copyright": 255, "privacy_policy": 255,
	"input_placeholder": 255, "custom_disclaimer": 512, "show_workflow_steps": 0, "use_icon_as_answer_icon": 0,
}

func (d *Document) validateSite() error {
	for k, v := range d.Site {
		limit, ok := siteFields[k]
		if !ok {
			delete(d.Site, k)
			continue
		}
		if limit == 0 {
			if _, ok := v.(bool); !ok {
				return Invalid("Invalid Site option.")
			}
		} else if v == nil && k != "title" && k != "custom_disclaimer" && k != "default_language" {
			continue
		} else if s, ok := v.(string); !ok || limit > 0 && utf8.RuneCountInString(s) > limit || k == "default_language" && s == "" || k == "icon_type" && s != "emoji" && s != "image" && s != "link" {
			return Invalid(fmt.Sprintf("Invalid Site field: %s", k))
		}
	}
	return nil
}

func SiteDocument(site map[string]any) map[string]any {
	for k := range site {
		if _, ok := siteFields[k]; !ok {
			delete(site, k)
		}
	}
	return site
}

type Transfers interface {
	RosterAgentForApp(context.Context, Scope) (string, error)
	ReadAgentPackage(context.Context, Scope, string, bool) (AgentExportSource, error)
	ExistingWorkflowTools(context.Context, string) (map[string]string, error)
	WorkflowPackageTools(context.Context, string, []string) ([]ToolPackageSource, error)
	ReadAppPackage(context.Context, Scope, string, bool) (AppPackageSource, error)
	DiscardPackageFiles(context.Context, Scope, []PackageFile)
	ImportAgent(context.Context, Scope, AgentImport) (Scope, []View, error)
	Export(context.Context, Scope, string, bool) (Document, error)
	CopyDocument(context.Context, Scope) (Document, error)
	Import(context.Context, Scope, Document, *string) (string, string, []View, error)
	Remember(context.Context, string, PendingImport) error
	Take(context.Context, string, Scope) (PendingImport, error)
	SaveDependencies(context.Context, Scope, []map[string]any) error
	Dependencies(context.Context, Scope) ([]map[string]any, error)
}

type CreatorsPlatform interface {
	Upload(ctx context.Context, filename string, archive io.Reader, size int64) (string, error)
	RedirectURL(claim, code string) string
}

type Downloader interface {
	Download(context.Context, string, io.Writer, int64) (int64, error)
}
