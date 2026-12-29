package domain

import (
	"strings"
	"time"
)

type EndpointChange struct {
	Action, ID, Identifier, Name string
	Settings                     Object
}

type Endpoint struct {
	ID          string      `json:"id"`
	Created     time.Time   `json:"created_at"`
	Updated     time.Time   `json:"updated_at"`
	Tenant      string      `json:"tenant_id"`
	Plugin      string      `json:"plugin_id"`
	Settings    Credentials `json:"settings"`
	Expired     time.Time   `json:"expired_at"`
	Name        string      `json:"name"`
	Enabled     bool        `json:"enabled"`
	URL         string      `json:"url"`
	Hook        string      `json:"hook_id"`
	Declaration struct {
		Settings  []EndpointSetting `json:"settings"`
		Endpoints []struct {
			Path   string `json:"path"`
			Method string `json:"method"`
			Hidden bool   `json:"hidden"`
		} `json:"endpoints"`
	} `json:"declaration"`
}

type EndpointSetting struct {
	Type     string  `json:"type"`
	Name     string  `json:"name"`
	Scope    *string `json:"scope"`
	Required bool    `json:"required"`
	Default  any     `json:"default"`
	Options  []struct {
		Value string `json:"value"`
		Label Object `json:"label"`
	} `json:"options"`
	Multiple    bool    `json:"multiple"`
	Label       Object  `json:"label"`
	Help        Object  `json:"help"`
	URL         *string `json:"url"`
	Placeholder Object  `json:"placeholder"`
}

func (e *Endpoint) Prepare(template string) error {
	if e.ID == "" || e.Hook == "" || e.Settings == nil || !ValidPluginID(e.Plugin) {
		return ErrProtocol
	}
	if e.URL == "" {
		e.URL = strings.ReplaceAll(template, "{hook_id}", e.Hook)
	}
	if e.Declaration.Settings == nil {
		e.Declaration.Settings = []EndpointSetting{}
	}
	var secrets []string
	for _, f := range e.Declaration.Settings {
		if f.Name == "" || f.Type == "" {
			return ErrProtocol
		}
		if f.Type == "secret-input" {
			if v := e.Settings[f.Name]; v != nil {
				if _, ok := v.(string); !ok {
					return ErrProtocol
				}
			}
			secrets = append(secrets, f.Name)
		}
	}
	e.Settings = e.Settings.MaskTool(secrets)
	return nil
}
