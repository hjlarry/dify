package usecase

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func (c *Console) PersonalGrant(ctx context.Context, secret string) (domain.PersonalGrant, error) {
	id := crypto.PersonalID(secret)
	if id == "" {
		return domain.PersonalGrant{}, domain.ErrPersonalInvalid
	}
	if c.Config.SecretKey == "" {
		return domain.PersonalGrant{}, domain.ErrUnavailable
	}
	return c.Accounts.AuthenticatePersonal(ctx, id, func(owner, digest string) bool {
		return crypto.VerifyPersonal(c.Config.SecretKey, id, owner, secret, digest)
	})
}

func (c *Console) PersonalPage(ctx context.Context, account, token string, page, limit int) ([]domain.PersonalDetails, int64, error) {
	details, n, err := c.Accounts.PersonalPage(ctx, account, token, page, limit)
	if err != nil {
		return nil, 0, err
	}
	var ids []string
	for _, row := range details {
		for _, r := range row.Resources {
			if r.Available && r.Kind != "app_deployment" {
				ids = append(ids, r.ID)
			}
		}
	}
	var visible []domain.PersonalResource
	if len(ids) != 0 {
		visible, err = c.PersonalResources(ctx, account, domain.PersonalFilter{Wanted: ids, Limit: 2 * len(ids)})
		if err != nil {
			return nil, 0, err
		}
	}
	projectPersonal(details, visible)
	return details, n, nil
}

// Saved references survive loss of access so the owner can remove them.
// Only replace the snapshot when the same resource is still visible in
// the workspace recorded at grant time.
func projectPersonal(details []domain.PersonalDetails, visible []domain.PersonalResource) {
	live := make(map[domain.PersonalRef]domain.PersonalResource, len(visible))
	for _, r := range visible {
		live[r.PersonalRef] = r
	}
	for i := range details {
		d := &details[i]
		d.Token.ResourceCount, d.Token.WorkspaceCount = len(d.Resources), len(d.Workspaces)
		d.Token.Unavailable = 0
		for _, w := range d.Workspaces {
			if !w.Available {
				d.Token.Unavailable++
			}
		}
		for j := range d.Resources {
			r := &d.Resources[j]
			if r.Available {
				if v, ok := live[r.PersonalRef]; ok && v.Tenant == r.Tenant {
					*r = v
					continue
				}
				reason := "access_removed"
				if r.Kind == "app_deployment" && !r.Current {
					reason = "workspace_not_current"
				}
				r.Available, r.Reason = false, &reason
			}
			if r.Reason == nil || *r.Reason != "workspace_not_current" {
				d.Token.Unavailable++
			}
		}
		if d.Token.Unavailable != 0 && d.Token.Status == "active" {
			d.Token.Status = "access_issue"
		}
	}
}

func (c *Console) visiblePersonal(ctx context.Context, account string, refs []domain.PersonalRef) ([]domain.PersonalResource, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	ids := make([]string, len(refs))
	for i, r := range refs {
		ids[i] = r.ID
	}
	return c.PersonalResources(ctx, account, domain.PersonalFilter{Wanted: ids, Limit: 2 * len(ids)})
}

type CreatedPersonal struct {
	domain.PersonalToken
	Secret *string `json:"secret"`
}

func (c *Console) CreatePersonal(ctx context.Context, account string, change domain.PersonalChange, days int, key *string) (CreatedPersonal, error) {
	var result CreatedPersonal
	if change.Scopes == nil || days != 0 && days != 30 && days != 90 && days != 180 && days != 365 {
		return result, domain.Reject(400, "bad_request", "Unsupported expiration or scope.")
	}
	if key != nil && (strings.TrimSpace(*key) == "" || utf8.RuneCountInString(*key) > 128 || strings.ContainsRune(*key, 0)) {
		return result, domain.Reject(400, "bad_request", "Idempotency-Key must contain between 1 and 128 characters.")
	}
	if err := change.Normalize(); err != nil {
		return result, err
	}
	fingerprint, err := change.Scopes.Fingerprint(change.Name, days)
	if err != nil {
		return result, err
	}
	existing := func() (CreatedPersonal, error) {
		if key == nil {
			return CreatedPersonal{}, nil
		}
		id, err := c.Accounts.PersonalCreationByKey(ctx, account, *key, fingerprint)
		if err != nil || id == "" {
			return CreatedPersonal{}, err
		}
		rows, _, err := c.PersonalPage(ctx, account, id, 1, 1)
		if err != nil {
			return CreatedPersonal{}, err
		}
		return CreatedPersonal{PersonalToken: rows[0].Token}, nil
	}
	if prev, err := existing(); err != nil || prev.ID != "" {
		return prev, err
	}
	visible, err := c.visiblePersonal(ctx, account, change.Scopes.Resources)
	if err != nil {
		return result, err
	}
	request, secret, err := c.issuePersonal(account, domain.PersonalCreation{Name: change.Name, Key: key, Fingerprint: fingerprint, Days: days, Scopes: *change.Scopes})
	if err != nil {
		return result, err
	}
	detail, created, err := c.Accounts.CreatePersonal(ctx, account, request, visible)
	if err != nil {
		return result, err
	}
	if !created {
		prev, err := existing()
		if err == nil && prev.ID == "" {
			return result, domain.ErrPersonalReplay
		}
		return prev, err
	}
	result.PersonalToken = detail.Token
	result.ResourceCount = len(detail.Resources)
	result.WorkspaceCount = len(detail.Workspaces)
	result.Secret = &secret
	return result, nil
}

func (c *Console) UpdatePersonal(ctx context.Context, account, token string, in domain.PersonalChange) (domain.PersonalDetails, error) {
	var empty domain.PersonalDetails
	if err := in.Normalize(); err != nil {
		return empty, err
	}
	var refs []domain.PersonalRef
	if in.Scopes != nil {
		refs = in.Scopes.Resources
	} else {
		before, _, err := c.Accounts.PersonalPage(ctx, account, token, 1, 1)
		if err != nil {
			return empty, err
		}
		for _, r := range before[0].Resources {
			refs = append(refs, r.PersonalRef)
		}
	}
	visible, err := c.visiblePersonal(ctx, account, refs)
	if err != nil {
		return empty, err
	}
	row, err := c.Accounts.UpdatePersonal(ctx, account, token, in, visible)
	if err != nil {
		return empty, err
	}
	details := []domain.PersonalDetails{row}
	projectPersonal(details, visible)
	return details[0], nil
}

// PrepareAgentPAT signs a token without persisting it. The Agent transaction
// must insert and encrypt it together with the replacement of the old token.
func (c *Console) PrepareAgentPAT(account, agent string) (domain.PersonalCreation, string, error) {
	title := []rune("Agent: " + agent)
	in := domain.PersonalCreation{Name: strings.TrimSpace(string(title[:min(255, len(title))])), Scopes: domain.PersonalScopes{ResourceMode: "none", WorkspaceMode: "none"}}
	var err error
	in.Fingerprint, err = in.Scopes.Fingerprint(in.Name, 0)
	if err != nil {
		return in, "", err
	}
	if c.Config.SecretKey == "" {
		return in, "", domain.Reject(503, "service_unavailable", "Personal access token signing key is unavailable.")
	}
	return c.issuePersonal(account, in)
}

func (c *Console) issuePersonal(account string, in domain.PersonalCreation) (domain.PersonalCreation, string, error) {
	id, secret, digest, err := crypto.IssuePersonal(c.Config.SecretKey, account)
	if err != nil {
		return in, "", err
	}
	in.ID, in.Digest, in.LastFour = id, digest, secret[len(secret)-4:]
	return in, secret, nil
}
