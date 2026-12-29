package domain

import "errors"

var (
	ErrFileTenant = errors.New("tenant not found")
	ErrFileUser   = errors.New("user not found")
	ErrFileAccess = errors.New("File is not accessible.")
	ErrFileGrant  = errors.New("The plugin file upload request is invalid or expired.")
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
