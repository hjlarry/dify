package usecase

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type InviteResult struct {
	Email   string  `json:"email"`
	Status  string  `json:"status"`
	URL     *string `json:"url,omitempty"`
	Message string  `json:"message,omitempty"`
	Account string  `json:"-"`
}

func (c *Console) inviteRole(ctx context.Context, sc domain.ConsoleSubject, role string, open bool) (string, error) {
	if !c.Config.RBACEnabled {
		switch role {
		case "admin", "editor", "normal":
			return role, nil
		case "dataset_operator":
			if c.Config.DatasetOperators {
				return role, nil
			}
		}
		return "", domain.ErrMemberInvalidRole
	}
	if open {
		ids, err := c.roleIDs(ctx, sc.ID, sc.AccountID)
		if err != nil {
			return "", err
		}
		if id := ids[role]; id != "" && role != "owner" {
			return id, nil
		}
		return "", domain.ErrMemberInvalidRole
	}
	// The RBAC console supplies a concrete ID, including for custom roles.
	for page := 1; ; page++ {
		list, err := c.Enterprise.WorkspaceRoles(ctx, sc.ID, sc.AccountID, commercial.RoleQuery{Page: page, Limit: 100})
		if err != nil {
			return "", err
		}
		for _, r := range list.Data {
			if r.ID == role && (!r.System() || r.Tag != "owner" && (r.Tag != "dataset_operator" || c.Config.DatasetOperators)) {
				return role, nil
			}
		}
		if len(list.Data) == 0 || list.Pagination == nil || list.Pagination.Page != page || page >= list.Pagination.Pages {
			break
		}
	}
	return "", domain.ErrMemberInvalidRole
}

func (c *Console) InviteMembers(ctx context.Context, sc domain.ConsoleSubject, emails []string, role, language string, open bool) ([]InviteResult, error) {
	if open && (len(emails) != 1 || role != "admin" && role != "normal") {
		return nil, domain.ErrMemberInvalidRole
	}
	if err := c.manageMembers(ctx, sc, sc.ID); err != nil {
		return nil, err
	}
	if c.Config.EnterpriseEnabled {
		policy, err := c.Enterprise.WorkspacePolicy(ctx, sc.ID)
		if err != nil {
			return nil, err
		}
		if !policy.AllowInvite {
			return nil, domain.Reject(403, "forbidden", "Workspace policy prohibits member invitations")
		}
	}
	assign, err := c.inviteRole(ctx, sc, role, open)
	if err != nil {
		return nil, err
	}
	var brand mailBrand
	if c.Config.MailConfigured {
		if brand, err = c.mailBrand(ctx); err != nil {
			return nil, err
		}
	}
	var results []InviteResult
	err = c.Sessions.WithInvitations(ctx, sc.ID, func(ctx context.Context) error {
		seen := map[string]bool{}
		plans := make([]invitePlan, 0, len(emails))
		for _, address := range emails {
			email := strings.ToLower(address)
			key := domain.NormalizedEmail(email)
			if seen[key] {
				continue
			}
			seen[key] = true
			a, err := c.Accounts.InviteAccount(ctx, sc.ID, email)
			if err != nil {
				return err
			}
			plans = append(plans, invitePlan{Email: email, Account: a})
		}
		if err := c.admitInvitations(ctx, sc.ID, plans); err != nil {
			return err
		}
		for _, plan := range plans {
			v, err := c.inviteOne(ctx, sc, plan, assign, language, brand)
			if err != nil && open {
				return err
			}
			if !open {
				switch {
				case errors.Is(err, domain.ErrAlreadyMember), err == nil && v.URL == nil:
					v.Status, v.Message = "already_member", "Account already in workspace."
				case err != nil:
					if ctx.Err() != nil {
						return ctx.Err()
					}
					v.Status, v.Message = "failed", "Unable to invite member."
					var r *domain.Rejection
					if errors.As(err, &r) {
						v.Message = r.Message
					}
				}
			}
			results = append(results, v)
		}
		return nil
	})
	return results, err
}

func (c *Console) inviteOne(ctx context.Context, sc domain.ConsoleSubject, plan invitePlan, role, language string, brand mailBrand) (InviteResult, error) {
	result := InviteResult{Email: plan.Email}
	if plan.Account.ID == "" {
		if err := c.checkEmailFreeze(ctx, plan.Email); err != nil {
			return result, err
		}
	}
	prepared, err := c.Accounts.PrepareInvitation(ctx, sc, domain.PrepareInvitation{Email: plan.Email, Language: language, Account: plan.Account, RBAC: c.Config.RBACEnabled})
	if err != nil {
		return result, err
	}
	a := prepared.Recipient
	result.Account = a.ID
	if c.Config.RBACEnabled && a.Role == "" {
		if _, err = c.Enterprise.ReplaceRoles(ctx, sc.ID, sc.AccountID, a.ID, "", []string{role}); err != nil {
			return result, err
		}
		if err = c.membershipJoined(ctx, sc.ID, sc.AccountID, a.ID); err != nil {
			return result, err
		}
		if a.Status != "pending" {
			result.Status = "success"
			return result, nil
		}
	}
	setup := a.Status == "pending"
	link := domain.Invitation{Token: uuid.NewString(), WorkspaceID: sc.ID, Email: a.Email, AccountID: a.ID, Role: role, RequiresSetup: &setup}
	base := strings.TrimRight(c.Config.ConsoleWebURL, "/") + "/activate?"
	var mail *domain.AccountMail
	if c.Config.MailConfigured {
		if a.Language != "" {
			language = a.Language
		}
		m, err := brand.message("invite_member", language, c.Config.EmailLocales, a.Email, map[string]string{
			"url": base + "token=" + link.Token, "workspace_name": prepared.Workspace, "inviter_name": prepared.Inviter,
		})
		if err != nil {
			return result, err
		}
		m.Invitation = link.Token
		mail = &m
	}
	if err = c.Sessions.ReplaceInvitations(ctx, link, mail, c.Config.InviteTTL); err != nil {
		return result, err
	}
	address := base + "email=" + url.QueryEscape(plan.Email) + "&token=" + link.Token
	result.Status, result.URL = "success", &address
	return result, nil
}
