package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func (s *Service) OpenCallFile(ctx context.Context, auth domain.FileAuthority, live bool) (domain.CallFileOwner, error) {
	var empty domain.CallFileOwner
	native, err := uuid.Parse(auth.Native)
	if err != nil || auth.Call == "" && auth.Capability == "" || (auth.Call == "") != (auth.Token == "") {
		return empty, domain.ErrCallFileDenied
	}
	launch := ""
	if auth.Capability != "" {
		if s.Providers == nil || s.Providers.Auth == nil {
			return empty, domain.ErrCallFileDenied
		}
		id, _, err := domain.VerifyCallCapability(s.Providers.Auth.Config.SecretKey, auth.Capability, auth.Native)
		if err != nil || auth.Call != "" && id != auth.Call {
			return empty, domain.ErrCallFileDenied
		}
		if auth.Call == "" {
			p, err := s.OpenCalls(ctx, auth.Capability, auth.Native)
			if err != nil || p.Call != "" {
				return empty, domain.ErrCallFileDenied
			}
			launch = id
		}
	}
	o, err := s.callFileOwner(ctx, launch, native.String(), auth.Call, auth.Token, live)
	if err != nil {
		return empty, err
	}
	if auth.Call != "" && auth.Capability != "" {
		p, err := s.OpenCalls(ctx, auth.Capability, auth.Native)
		if err != nil || p.Call != auth.Call || p.Root != o.Parent.Root {
			return empty, domain.ErrCallFileDenied
		}
	}
	return o, nil
}

func (s *Service) callFileOwner(ctx context.Context, launch, native, child, token string, live bool) (domain.CallFileOwner, error) {
	o, err := s.Runs.FileOwner(ctx, launch, native, child, token, live)
	if err != nil {
		return domain.CallFileOwner{}, err
	}
	policy := s.callPolicy()
	policy.Historical = !live
	if _, err = policy.Parent(ctx, o.Parent); err != nil {
		return domain.CallFileOwner{}, domain.ErrCallFileDenied
	}
	return o, nil
}

func (s *Service) CallTools(j domain.Job, o domain.CallFileOwner) (nodes.ToolRuntime, error) {
	if !o.Valid() || s.Knowledge == nil {
		return nodes.ToolRuntime{}, domain.ErrCallFileDenied
	}
	files := s.files(j)
	files.CallURI = s.callDownloadURI(o)
	files.Writer = repo.CallWriter{Runs: s.Runs, Owner: o}
	files.CallLookup = func(ctx context.Context, method, id string) (knowledge.Upload, error) {
		return s.CallContent(ctx, o, method, id)
	}
	return s.agentTools(j.Execution, files), nil
}

// A producer can see its own files and explicit deliveries. For children,
// a parent resource additionally needs selection at start or in a supplement.
func (s *Service) CallContent(ctx context.Context, o domain.CallFileOwner, method, id string) (knowledge.Upload, error) {
	var empty knowledge.Upload
	if !o.Valid() || !domain.CallUUID(id) || s.Knowledge == nil || method != "local_file" && method != "tool_file" {
		return empty, domain.ErrCallFileDenied
	}
	p := o.Parent
	if o.Child != "" {
		if method == "tool_file" {
			f, err := s.Knowledge.Files.Store.ToolFile(ctx, p.Tenant, id)
			if err != nil {
				return empty, domain.ErrCallFileDenied
			}
			if f.AgentRun == o.Native {
				if _, err = s.Runs.FileOwner(ctx, p.ID, o.Native, o.Child, "", true); err != nil {
					return empty, err
				}
				return f, nil
			}
			delivered, err := s.Runs.NestedDelivery(ctx, o, id)
			if err != nil {
				return empty, err
			}
			if delivered {
				return f, nil
			}
		}
		if err := s.Runs.ChildMaterial(ctx, o, id); err != nil {
			return empty, err
		}
	}
	matches, err := s.Runs.CallMaterials(ctx, p, []string{id}, false)
	if errors.Is(err, domain.ErrMaterialMissing) {
		return empty, err
	}
	if err != nil || len(matches) != 1 || matches[0].TransferMethod != method {
		return empty, domain.ErrCallFileDenied
	}
	m := matches[0]
	if method == "tool_file" {
		u, err := s.Knowledge.Files.Store.ToolFile(ctx, p.Tenant, id)
		if err != nil || u.Key != m.Key {
			return empty, domain.ErrCallFileDenied
		}
		return u, nil
	}
	return knowledge.Upload{ID: id, Tenant: p.Tenant, Key: m.Key, Name: m.Filename, Media: m.MIMEType, Size: m.Size, Extension: m.Extension, Storage: s.Knowledge.Files.Objects.Kind()}, nil
}

func (s *Service) ReopenCallFile(ctx context.Context, launch, native, child string, live bool) (domain.CallFileOwner, error) {
	if !domain.CallUUID(launch) {
		return domain.CallFileOwner{}, domain.ErrCallFileDenied
	}
	return s.callFileOwner(ctx, launch, native, child, "", live)
}

func (s *Service) CallTicketURI(purpose string, c domain.CallFileTicket) (string, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return "", domain.ErrCallFileDenied
	}
	value, err := s.Knowledge.Files.Preview.SealTicket("agent-call-files:"+purpose, raw, time.Now())
	if err != nil {
		return "", domain.ErrCallFileDenied
	}
	if purpose == "reply" {
		value = "reply." + value
		purpose = "download"
	}
	return "/files/agent-call/" + purpose + "?ticket=" + value, nil
}
