package usecase

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

const (
	fileAudience    = "dify-files"
	contentAudience = "dify-files-content"
)

func (f Files) grantToken(owner domain.DeploymentUser, scopes []string, expiry int64) (string, error) {
	if f.Preview.Secret == "" {
		return "", domain.ErrInvalidGrant
	}
	return crypto.IssueHS256JWT(domain.Object{"aud": fileAudience, "sub": owner.User, "tenant_id": owner.Tenant, "app_id": owner.App, "scopes": scopes, "exp": expiry}, f.Preview.Secret)
}

func (f Files) AuthorizeDeployment(token, scope string, now time.Time) (domain.DeploymentUser, error) {
	var user domain.DeploymentUser
	claims, err := crypto.VerifyAudienceJWT(token, f.Preview.Secret, fileAudience, now)
	if err != nil {
		return user, domain.ErrInvalidGrant
	}
	for name, dest := range map[string]*string{"tenant_id": &user.Tenant, "app_id": &user.App, "sub": &user.User} {
		v, _ := claims[name].(string)
		id, err := uuid.Parse(v)
		if err != nil {
			return domain.DeploymentUser{}, domain.ErrInvalidGrant
		}
		*dest = id.String()
	}
	scopes, ok := claims["scopes"].([]any)
	if !ok {
		return domain.DeploymentUser{}, domain.ErrInvalidGrant
	}
	allowed := false
	for _, raw := range scopes {
		current, _ := raw.(string)
		if !domain.ValidGrantScope(current) {
			return domain.DeploymentUser{}, domain.ErrInvalidGrant
		}
		if current == scope {
			allowed = true
		}
	}
	if !allowed {
		return domain.DeploymentUser{}, domain.ErrGrantScope
	}
	return user, nil
}

func (f Files) contentURLs(ref domain.GrantFileRef, now time.Time) (string, string, error) {
	if f.Preview.Secret == "" || f.Preview.Timeout < time.Second {
		return "", "", domain.ErrInvalidGrant
	}
	path := "/files/appdeploy/" + ref.ID + "/content?token="
	sign := func(base string) (string, error) {
		var nonce [8]byte
		_, _ = rand.Read(nonce[:])
		token, err := crypto.IssueHS256JWT(domain.Object{"aud": contentAudience, "kind": ref.Kind, "file_id": ref.ID, "nonce": hex.EncodeToString(nonce[:]), "exp": now.Add(f.Preview.Timeout).Unix()}, f.Preview.Secret)
		if err != nil {
			return "", err
		}
		return strings.TrimRight(base, "/") + path + token, nil
	}
	external, err := sign(f.BaseURL)
	if err != nil {
		return "", "", err
	}
	internal, err := sign(cmp.Or(f.InternalURL, f.BaseURL))
	return external, internal, err
}

func (f Files) contentKind(token, file string, now time.Time) (string, error) {
	claims, err := crypto.VerifyAudienceJWT(token, f.Preview.Secret, contentAudience, now)
	kind, _ := claims["kind"].(string)
	id, ok := claims["file_id"].(string)
	if err != nil || !ok || (kind != "tool" && kind != "upload") {
		return "", domain.ErrInvalidGrant
	}
	if id != file {
		return "", domain.ErrGrantFile
	}
	return kind, nil
}
