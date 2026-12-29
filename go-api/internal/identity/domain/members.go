package domain

import "github.com/langgenius/dify/go-api/internal/commercial"

type MemberQuery struct {
	Keyword, Language string
	Operators         bool
	Page, Limit       int32
}

type MemberList struct {
	Accounts []Member `json:"accounts"`
	Total    *int     `json:"total,omitempty"`
	Pending  *int     `json:"pending_total,omitempty"`
}

type Member struct {
	ID         string                  `json:"id"`
	Name       string                  `json:"name"`
	Email      string                  `json:"email"`
	Avatar     *string                 `json:"avatar"`
	AvatarURL  *string                 `json:"avatar_url"`
	LastLogin  *int64                  `json:"last_login_at"`
	LastActive *int64                  `json:"last_active_at"`
	Created    *int64                  `json:"created_at"`
	Role       string                  `json:"role"`
	Roles      []commercial.MemberRole `json:"roles"`
	Status     string                  `json:"status"`
}
