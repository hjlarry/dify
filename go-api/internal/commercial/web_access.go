package commercial

import (
	"context"
	"errors"
)

var ErrWebAppAccess = errors.New("web app access settings are unavailable")

type WebAccess struct {
	Mode    string   `json:"access_mode"`
	Groups  []string `json:"group_ids"`
	Members []string `json:"member_ids"`
}

func (a WebAccess) Known() bool {
	switch a.Mode {
	case "public", "private", "private_all", "sso_verified":
		return true
	}
	return false
}

type WebSubjects struct {
	Groups  []WebGroup  `json:"groups"`
	Members []WebMember `json:"members"`
}
type WebGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int    `json:"size"`
}
type WebMember struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Email  string `json:"email"`
	Avatar string `json:"avatar"`
}

func (CommunityPorts) WebAppSubjects(context.Context, string) (WebSubjects, error) {
	return WebSubjects{}, ErrWebAppAccess
}
func (CommunityPorts) SetWebAppAccess(context.Context, string, WebAccess) error {
	return ErrWebAppAccess
}
func (CommunityPorts) InitializeWebAppAccess(context.Context, string, string) error {
	return ErrWebAppAccess
}
func (CommunityPorts) CleanupWebApp(context.Context, string) error { return ErrWebAppAccess }
