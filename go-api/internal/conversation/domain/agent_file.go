package domain

import (
	"errors"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

var (
	ErrFileTenant = errors.New("tenant not found")
	ErrFileUser   = errors.New("user not found")
	ErrFileAccess = errtext.New("File is not accessible.")
	ErrFileGrant  = errtext.New("The plugin file upload request is invalid or expired.")
)

type FileOwner struct {
	Tenant       string `json:"tenant_id"`
	User         string `json:"user_id"`
	Role         string `json:"user_from"`
	Conversation string `json:"conversation_id"`
}

func (o FileOwner) ActorRole() string {
	if o.Role == "" {
		return "end-user"
	}
	return o.Role
}

type AgentUpload struct {
	FileOwner
	Filename  string             `json:"filename"`
	MIME      string             `json:"mimetype"`
	MaxSize   *int64             `json:"max_size"`
	Authority *run.FileAuthority `json:"agent_call_authority"`
}
type FileMapping struct {
	Method    string `json:"transfer_method"`
	Reference string `json:"reference"`
	URL       string `json:"url"`
}
type AgentDownload struct {
	Tenant    string             `json:"tenant_id"`
	User      string             `json:"user_id"`
	Role      string             `json:"user_from"`
	Origin    string             `json:"invoke_from"`
	File      FileMapping        `json:"file"`
	Frontend  bool               `json:"for_frontend"`
	Authority *run.FileAuthority `json:"agent_call_authority"`
}
