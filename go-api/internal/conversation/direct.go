package conversation

import (
	"context"
	"encoding/json"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func (s *Service) PrepareDirect(ctx context.Context, r domain.Request) (domain.Direct, error) {
	var d domain.Direct
	if r.Mode != "chat" && r.Mode != "agent-chat" {
		return d, domain.ErrInvalid
	}
	t, prev, err := s.Store.Prepare(ctx, r)
	if err != nil {
		return d, err
	}
	if !t.Fresh && prev.Mode != t.Mode {
		return d, domain.ErrConversation
	}
	config, raw, err := s.Store.ModelConfig(ctx, t, prev.ModelConfig)
	if err != nil {
		return d, err
	}
	if r.ExpectedModelConfig != "" && config != r.ExpectedModelConfig {
		return d, domain.ErrChanged
	}
	t.ModelConfig = config
	if len(r.Override) > 0 {
		if r.Origin != "debugger" {
			return d, domain.ErrInvalid
		}
		t.Overrides, raw = string(r.Override), r.Override
	}
	d.Turn = t
	return s.prepareForm(ctx, d, r, raw)
}

func (s *Service) prepareForm(ctx context.Context, d domain.Direct, r domain.Request, raw []byte) (domain.Direct, error) {
	if err := d.Configure(raw); err != nil {
		return d, err
	}
	if d.Origin == "debugger" {
		d.Config.Sources.Enabled = true
	}
	values, err := nodes.PrepareLegacyInputs(ctx, d.Config.Form, r.Inputs)
	if err != nil {
		return d, identity.Reject(400, "invalid_param", err.Error())
	}
	d.Values, d.InputOrder = values.Inputs, values.Order
	d.Inputs, err = json.Marshal(d.Values)
	if err != nil {
		return d, err
	}
	d.Introduction = domain.Prompt(d.Config.Opening, d.Values)
	if d.Config.Upload.Enabled && len(r.Files) > 0 {
		files, err := nodes.SystemFiles(ctx, string(raw), r.Files, s.Workflows.InputFiles(d.Owner()))
		if err != nil {
			return d, domain.ErrFile
		}
		for _, v := range files {
			file, ok := v.(engine.File)
			if !ok {
				return d, domain.ErrFile
			}
			d.Files = append(d.Files, file)
		}
	}
	return d, nil
}
