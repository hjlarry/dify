package adapter

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

const dynamicPath = "dynamic_select/fetch_parameter_options"

func (c *Client) DynamicOptions(ctx context.Context, d domain.Dispatch, action, parameter string) ([]domain.Object, error) {
	data := domain.Object{"provider_action": action, "parameter": parameter, "credential_type": d.CredentialType}
	var result struct {
		Options []struct {
			Value any               `json:"value"`
			Label map[string]string `json:"label"`
			Icon  *string           `json:"icon"`
			Show  []struct {
				Variable string `json:"variable"`
				Value    string `json:"value"`
			} `json:"show_on"`
		} `json:"options"`
	}
	if err := c.first(ctx, d, dynamicPath, data, &result); err != nil {
		return nil, err
	}
	if result.Options == nil {
		return nil, domain.ErrProtocol
	}
	out := make([]domain.Object, 0, len(result.Options))
	for _, option := range result.Options {
		var value string
		switch v := option.Value.(type) {
		case string:
			value = v
		case json.Number:
			value = v.String()
		case bool:
			if v {
				value = "True"
			} else {
				value = "False"
			}
		default:
			return nil, domain.ErrProtocol
		}
		en, ok := option.Label["en_US"]
		if !ok {
			return nil, domain.ErrProtocol
		}
		label := domain.Object{"en_US": en}
		for _, lang := range []string{"zh_Hans", "ja_JP", "pt_BR"} {
			label[lang] = en
			if v := option.Label[lang]; v != "" {
				label[lang] = v
			}
		}
		show := make([]domain.Object, 0, len(option.Show))
		for _, rule := range option.Show {
			show = append(show, domain.Object{"variable": rule.Variable, "value": rule.Value})
		}
		out = append(out, domain.Object{"value": value, "label": label, "icon": option.Icon, "show_on": show})
	}
	return out, nil
}

// Only anonymous lookups may forward a short public rejection. A daemon
// response to a credentialed request can contain the credential itself.
func anonymousParameterError(line []byte, err error) error {
	var rep envelope
	if json.Unmarshal(line, &rep) == nil && rep.Code != nil && *rep.Code > 0 && len(rep.Message) > 0 && len(rep.Message) <= 512 && !json.Valid([]byte(rep.Message)) {
		return &domain.ParameterError{Message: fmt.Sprintf("plugin daemon: %s, code: %d", rep.Message, *rep.Code)}
	}
	return err
}
