package transport

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func readSettingsChange(w http.ResponseWriter, r *http.Request, kind string, app *identity.OpenAppTarget) (domain.SettingsChange, bool) {
	change := domain.SettingsChange{Mode: app.Mode, AgentID: app.AgentID}
	model := "ServiceApiPatch"
	if kind == "app_info" {
		switch app.Mode {
		case "workflow":
			model = "AppInfoPatch"
		case "agent":
			model = "AgentAppInfoPatch"
		default:
			model = "ChatAppInfoPatch"
		}
	}
	if kind == "webapp" {
		switch app.Mode {
		case "workflow":
			model = "WorkflowWebAppPatch"
		case "advanced-chat":
			model = "AdvancedChatWebAppPatch"
		default:
			model = "ChatWebAppPatch"
		}
	}
	body, ok := httpserver.ReadOpenBody(w, r, model, 1<<20)
	if !ok {
		return change, false
	}
	switch kind {
	case "webapp":
		change.SiteEnabled = body.Bool("enabled", false)
		change.Site = openSitePatch(body, app.Mode)
	case "service_api":
		change.APIEnabled = body.Bool("enabled", true)
	case "app_info":
		p := &domain.Patch{}
		p.Name = body.String("name", false, 255)
		if p.Name != nil && *p.Name == "" {
			body.Reject("name", "string_too_short", "String should have at least 1 character")
		}
		p.Description = body.String("description", false, 400)
		p.IconType = iconTypePatch(body)
		p.Icon = body.String("icon", false, 255)
		p.IconBackground = body.String("icon_background", false, 255)
		p.MaxActive = maxActivePatch(body)
		if app.Mode != "workflow" {
			p.AnswerIcon = body.Bool("use_icon_as_answer_icon", false)
		}
		if app.Mode == "agent" {
			// The legacy agents.role column is varchar(64).
			change.Role = body.String("role", false, 64)
		}
		change.Info = p
	}
	return change, body.Valid(w)
}

func iconTypePatch(b *httpserver.OpenBody) *string {
	raw, ok := b.Take("icon_type", false)
	if !ok || raw == nil {
		return nil
	}
	s, _ := raw.(string)
	if s != "emoji" && s != "image" && s != "link" {
		b.Reject("icon_type", "literal_error", "Input should be <IconType.EMOJI: 'emoji'>, <IconType.IMAGE: 'image'> or <IconType.LINK: 'link'>")
		return nil
	}
	return &s
}

func maxActivePatch(b *httpserver.OpenBody) *int32 {
	const key = "max_active_requests"
	raw, ok := b.Take(key, false)
	if !ok || raw == nil {
		return nil
	}
	var count int64
	switch v := raw.(type) {
	case bool:
		if v {
			count = 1
		}
	case json.Number:
		n, err := v.Float64()
		if err != nil || math.Trunc(n) != n {
			b.Reject(key, "int_from_float", "Input should be a valid integer, got a number with a fractional part")
			return nil
		}
		count = int64(min(n, math.MaxInt32+1))
	case string:
		s := strings.TrimSpace(v)
		if base, frac, ok := strings.Cut(s, "."); ok && frac != "" && strings.Trim(frac, "0") == "" {
			s = base
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			b.Reject(key, "int_parsing", "Input should be a valid integer, unable to parse string as an integer")
			return nil
		}
		count = n
	default:
		b.Reject(key, "int_type", "Input should be a valid integer")
		return nil
	}
	if count < 0 {
		b.Reject(key, "greater_than_equal", "Input should be greater than or equal to 0")
		return nil
	}
	if count > math.MaxInt32 {
		b.Reject(key, "less_than_equal", "Input should be less than or equal to 2147483647")
		return nil
	}
	value := int32(count)
	return &value
}

func openSitePatch(b *httpserver.OpenBody, mode string) *domain.SitePatch {
	p := domain.SitePatch{
		Title: b.String("title", false, 255), Description: b.String("description", false, 0),
		IconType: iconTypePatch(b), Icon: b.String("icon", false, 255), IconBackground: b.String("icon_background", false, 255),
		DefaultLanguage: b.String("default_language", false, 255),
	}
	if p.DefaultLanguage != nil {
		if language, ok := identity.SupportedLanguage(*p.DefaultLanguage); ok {
			p.DefaultLanguage = &language
		} else {
			b.Reject("default_language", "value_error", "Value error, "+*p.DefaultLanguage+" is not a valid language.")
		}
	}
	p.Copyright = b.String("copyright", false, 255)
	p.Privacy = b.String("privacy_policy", false, 255)
	p.Disclaimer = b.String("custom_disclaimer", false, 0)
	if mode != "workflow" {
		p.Theme = b.String("chat_color_theme", false, 255)
		p.Inverted = b.Bool("chat_color_theme_inverted", false)
		p.AnswerIcon = b.Bool("use_icon_as_answer_icon", false)
		p.Placeholder = b.String("input_placeholder", false, 255)
	}
	if mode == "workflow" || mode == "advanced-chat" {
		p.ShowSteps = b.Bool("show_workflow_steps", false)
	}
	if p == (domain.SitePatch{}) {
		return nil
	}
	return &p
}
