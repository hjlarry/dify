package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) UpdateWhitelist(ctx context.Context, t commercial.AccessTarget, automatic bool) (commercial.ResourceWhitelist, error) {
	out, err := c.Enterprise.ResourceWhitelist(ctx, t, &automatic)
	if err != nil || !automatic {
		return out, err
	}
	return out, c.IncludeWorkspaceMembers(ctx, t)
}

func (c *Console) IncludeWorkspaceMembers(ctx context.Context, t commercial.AccessTarget) error {
	return c.Sessions.QueueAccessSync(ctx, domain.AccessSync{ID: uuid.NewString(), Tenant: t.Tenant, Actor: t.Actor, Kind: t.Kind, Resource: t.Resource})
}

// One claim processes one page. Only advance the cursor after the batch has
// been accepted. Replaying an append after a worker crash is idempotent.
func (c *Console) syncAccessPage(ctx context.Context, j *domain.AccessSync) (bool, error) {
	const pageSize = 500
	ids, err := c.Accounts.AccessSyncPage(ctx, *j, pageSize)
	if err != nil {
		return false, err
	}
	if len(ids) > 0 {
		resources := ids
		if j.Resource != "" {
			resources = []string{j.Resource}
		}
		configs, err := c.Enterprise.WhitelistConfigs(ctx, j.Tenant, j.Actor, j.Kind, resources)
		if err != nil {
			return false, err
		}
		var entries []commercial.WhitelistEntry
		for _, config := range configs.Data {
			if !config.Automatic {
				continue
			}
			accounts := []string{j.Member}
			if j.Resource != "" {
				accounts = ids
			}
			entries = append(entries, commercial.WhitelistEntry{Resource: config.Resource, Policy: "default", Accounts: accounts})
		}
		if len(entries) > 0 {
			if err = c.Enterprise.AppendWhitelist(ctx, j.Tenant, j.Actor, j.Kind, entries); err != nil {
				return false, err
			}
		} else if j.Resource != "" {
			// The administrator disabled inclusion after this job was scheduled.
			return false, nil
		}
	}
	if len(ids) == pageSize {
		j.After = ids[len(ids)-1]
		return true, nil
	}
	if j.Resource != "" {
		return false, nil
	}
	j.After = ""
	switch j.Kind {
	case "app":
		j.Kind = "dataset"
	case "dataset":
		j.Kind = "agent"
	default:
		return false, nil
	}
	return true, nil
}

func (c *Console) RunAccessSync(ctx context.Context, logger *slog.Logger) error {
	for ctx.Err() == nil {
		ok, err := c.processAccessSync(ctx)
		if err != nil && ctx.Err() == nil {
			logger.Error("workspace access synchronization failed", "error_type", accessSyncError(err))
		}
		if ok && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return ctx.Err()
}

var errSyncExhausted = errors.New("workspace access synchronization attempts exhausted")

func accessSyncError(err error) string {
	if errors.Is(err, errSyncExhausted) {
		return "attempts_exhausted"
	}
	return "retry"
}

func (c *Console) processAccessSync(ctx context.Context) (bool, error) {
	j, ok, err := c.Sessions.ClaimAccessSync(ctx)
	if err != nil || !ok {
		return false, err
	}
	work, cancel := context.WithTimeout(ctx, 40*time.Second)
	more, err := c.syncAccessPage(work, &j)
	cancel()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	var delay time.Duration
	switch {
	case err != nil && j.Attempts < 3:
		delay = time.Minute
		j.Attempts++
	case err != nil:
		err = errors.Join(err, errSyncExhausted)
	case more:
		delay = time.Nanosecond // immediately due at Redis millisecond precision
		j.Attempts = 0
	}
	done, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	return true, errors.Join(err, c.Sessions.SettleAccessSync(done, j, delay))
}

func (c *Console) membershipJoined(ctx context.Context, tenant, operator, member string) error {
	return errors.Join(c.memberBilling(ctx, tenant), c.queueJoinedMember(ctx, tenant, operator, member))
}

func (c *Console) memberBilling(ctx context.Context, tenant string) error {
	if c.Config.BillingEnabled || c.Config.Edition == "CLOUD" {
		return c.Sessions.InvalidateBilling(ctx, tenant)
	}
	return nil
}

func (c *Console) queueJoinedMember(ctx context.Context, tenant, operator, member string) error {
	if !c.Config.RBACEnabled {
		return nil
	}
	target, err := c.Accounts.MembershipForSync(ctx, tenant, operator, member)
	if err != nil {
		return err
	}
	if target.Role == "owner" || target.Status == "pending" {
		return nil
	}
	job := domain.AccessSync{ID: uuid.NewString(), Tenant: tenant, Actor: target.Actor, Kind: "app", Member: member, Join: target.Join}
	return c.Sessions.QueueAccessSync(ctx, job)
}

// The inner call can also update an existing role. Only a newly joined,
// non-pending member is eligible for automatic resource access.
func (c *Console) JoinWorkspaceMember(ctx context.Context, in domain.InnerMember) error {
	created, err := c.Accounts.JoinWorkspaceMember(ctx, in)
	if err != nil {
		return err
	}
	tenant, _ := uuid.Parse(in.Tenant)
	billing := c.memberBilling(ctx, tenant.String())
	if !created {
		return billing
	}
	account, _ := uuid.Parse(in.Account)
	syncErr := c.queueJoinedMember(ctx, tenant.String(), in.Operator, account.String())
	if errors.Is(syncErr, domain.ErrMemberMissing) {
		// An ownerless workspace may not have a principal to run the sync.
		slog.WarnContext(ctx, "no active workspace operator for resource access sync", "workspace_id", tenant.String())
		return billing
	}
	return errors.Join(billing, syncErr)
}
