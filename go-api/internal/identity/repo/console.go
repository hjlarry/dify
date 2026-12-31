package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Setup(ctx context.Context) (domain.SetupState, error) {
	if s.pool == nil {
		return domain.SetupState{}, domain.ErrUnavailable
	}
	row, err := sqlc.New(s.pool).SetupState(ctx)
	state := domain.SetupState{HasTenants: row.HasTenants}
	if row.SetupAt.Valid {
		state.At = &row.SetupAt.Time
	}
	return state, err
}

func (s *Store) Install(ctx context.Context, in domain.Installation) error {
	if s.pool == nil {
		return domain.ErrUnavailable
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockSetup(ctx); err != nil {
			return err
		}
		state, err := q.SetupState(ctx)
		if err != nil {
			return err
		}
		if state.HasTenants || state.SetupAt.Valid {
			return domain.ErrSetupDone
		}
		if err = q.CreateSetupAccount(ctx, sqlc.CreateSetupAccountParams{
			Account: in.AccountID, Name: in.Name, Email: in.Email, Normalized: domain.NormalizedEmail(in.Email),
			Digest: in.Digest, Salt: in.Salt, Language: in.Language, Zone: in.Zone, Ip: in.IP,
		}); err != nil {
			return err
		}
		// A failed commit can have an unknown outcome. Keep the key files
		// under the operation's unique IDs until persistence is certain.
		public, err := s.keys.Create(ctx, in.TenantID, false)
		if err != nil {
			return err
		}
		if err = q.CreateSetupTenant(ctx, sqlc.CreateSetupTenantParams{Tenant: in.TenantID, Name: in.Name + "'s Workspace", PublicKey: public}); err != nil {
			return err
		}
		if err = q.LinkOwner(ctx, sqlc.LinkOwnerParams{Tenant: in.TenantID, Account: in.AccountID}); err != nil {
			return err
		}
		if err = s.initializeWorkspacePlugins(ctx, q, in.TenantID); err != nil {
			return err
		}
		deployment, err := s.keys.Create(ctx, in.InstanceID, true)
		if err != nil {
			return err
		}
		return q.FinishSetup(ctx, sqlc.FinishSetupParams{Instance: in.InstanceID, PublicKey: deployment})
	})
}

func (s *Store) Candidates(ctx context.Context, email string) ([]domain.LoginAccount, error) {
	if s.pool == nil {
		return nil, domain.ErrUnavailable
	}
	rows, err := sqlc.New(s.pool).LoginCandidates(ctx, email)
	if err != nil {
		return nil, err
	}
	accounts := make([]domain.LoginAccount, 0, len(rows))
	for _, r := range rows {
		a := domain.LoginAccount{ID: r.ID, Name: r.Name, Email: r.Email, Status: r.Status}
		if r.Password != nil && r.PasswordSalt != nil {
			a.Digest = *r.Password
			a.Salt = *r.PasswordSalt
		}
		accounts = append(accounts, a)
	}
	return accounts, nil
}

func (s *Store) CompleteLogin(ctx context.Context, a domain.LoginAccount, ip string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if a.SetPassword {
			n, err := q.SetInvitePassword(ctx, sqlc.SetInvitePasswordParams{Account: a.ID, Email: a.Email, Digest: a.Digest, Salt: a.Salt})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrLogin
			}
		}
		n, err := q.CompleteLogin(ctx, sqlc.CompleteLoginParams{Account: a.ID, Email: a.Email, Ip: ip, Digest: a.Digest, Salt: a.Salt, Initialize: !a.AccountOnly})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrLogin
		}
		if a.AccountOnly {
			return nil
		}
		_, err = selectWorkspace(ctx, q, a.ID, "")
		if a.Invited && errors.Is(err, domain.ErrNoWorkspace) {
			return nil
		}
		return err
	})
}

func timestamp(t pgtype.Timestamp) *int64 {
	if !t.Valid {
		return nil
	}
	n := t.Time.Unix()
	return &n
}

func workspace(row sqlc.ActiveWorkspaceRow) domain.Workspace {
	return domain.Workspace{ID: row.TenantID, Name: row.Name, Role: row.Role, Status: row.Status, Current: row.Current, CreatedAt: row.CreatedAt.Time.Unix(), LastOpened: timestamp(row.LastOpenedAt), CustomConfig: row.CustomConfig}
}

// Callers hold the account row lock. Re-read after locking so a concurrent
// explicit switch is never undone by automatic workspace selection.
func selectWorkspace(ctx context.Context, q *sqlc.Queries, account, requested string) (domain.Workspace, error) {
	row, err := q.ActiveWorkspace(ctx, sqlc.ActiveWorkspaceParams{Account: account, Requested: requested})
	if err != nil {
		if requested != "" {
			return domain.Workspace{}, notFound(err, domain.ErrNotLinked)
		}
		return domain.Workspace{}, notFound(err, domain.ErrNoWorkspace)
	}
	if !row.Current || requested != "" {
		if _, err := q.SetCurrentWorkspace(ctx, sqlc.SetCurrentWorkspaceParams{Account: account, Tenant: row.TenantID}); err != nil {
			return domain.Workspace{}, err
		}
		row.Current = true
	}
	return workspace(row), nil
}

func (s *Store) Identity(ctx context.Context, account string) (domain.ConsoleSubject, error) {
	var sub domain.ConsoleSubject
	if s.pool == nil {
		return sub, domain.ErrUnavailable
	}
	q := sqlc.New(s.pool)
	status, err := q.AccountStatus(ctx, account)
	if err != nil {
		return sub, notFound(err, domain.ErrSession)
	}
	if status == "banned" {
		return sub, domain.ErrBanned
	}
	if status != "active" && status != "uninitialized" {
		return sub, domain.ErrSession
	}
	row, err := q.ActiveWorkspace(ctx, sqlc.ActiveWorkspaceParams{Account: account})
	if err != nil {
		return sub, notFound(err, domain.ErrNoWorkspace)
	}
	sub.AccountID = account
	sub.Uninitialized = status == "uninitialized"
	sub.Workspace = workspace(row)
	if !row.Current {
		sub.Workspace, err = s.Switch(ctx, account, "")
		if err != nil {
			return domain.ConsoleSubject{}, err
		}
	}
	return sub, q.TouchAccount(ctx, account)
}

func (s *Store) Switch(ctx context.Context, account, tenant string) (domain.Workspace, error) {
	var w domain.Workspace
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		status, err := q.LockAccount(ctx, account)
		if err != nil {
			return notFound(err, domain.ErrSession)
		}
		if status != "active" && status != "uninitialized" {
			return domain.ErrSession
		}
		w, err = selectWorkspace(ctx, q, account, tenant)
		return err
	})
	return w, err
}

func (s *Store) Profile(ctx context.Context, account string) (domain.AccountProfile, error) {
	p, err := sqlc.New(s.pool).AccountProfile(ctx, account)
	if err != nil {
		return domain.AccountProfile{}, notFound(err, domain.ErrSession)
	}
	return domain.AccountProfile{ID: p.ID, Name: p.Name, Email: p.Email, Avatar: p.Avatar, HasPassword: p.IsPasswordSet, Language: p.InterfaceLanguage, Theme: p.InterfaceTheme, Zone: p.Timezone,
		LastLogin: timestamp(p.LastLoginAt), LastIP: p.LastLoginIp, CreatedAt: p.CreatedAt.Time.Unix(), FirstWorkspace: timestamp(p.FirstWorkspaceCreatedAt),
		HasOwnedTenant: &p.HasOwnedTenant, HasTenant: &p.HasTenant}, nil
}

func (s *Store) UpdateProfile(ctx context.Context, account string, changes domain.ProfileUpdate) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if changes.Avatar != nil && *changes.Avatar != "" && !domain.ExternalAvatar(*changes.Avatar) {
			if _, err := q.LockAccount(ctx, account); err != nil {
				return notFound(err, domain.ErrSession)
			}
			id, err := uuid.Parse(*changes.Avatar)
			if err != nil {
				return domain.ErrAvatar
			}
			canonical := id.String()
			f, err := q.AccountAvatar(ctx, sqlc.AccountAvatarParams{Account: account, FileID: canonical})
			if err != nil {
				return notFound(err, domain.ErrAvatar)
			}
			if !domain.RasterAvatar(f.Extension, f.Media, false) {
				return domain.ErrAvatar
			}
			changes.Avatar = &canonical
		}
		n, err := q.UpdateProfile(ctx, sqlc.UpdateProfileParams{Account: account, Name: changes.Name, Avatar: changes.Avatar, Language: changes.Language, Theme: changes.Theme, Zone: changes.Zone})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrSession
		}
		return nil
	})
}

func (s *Store) AvatarTenant(ctx context.Context, owner, file string, assigned bool) (string, error) {
	row, err := sqlc.New(s.pool).AccountAvatar(ctx, sqlc.AccountAvatarParams{Account: owner, FileID: file})
	if err != nil {
		return "", notFound(err, domain.ErrAvatarNotFound)
	}
	if !domain.RasterAvatar(row.Extension, row.Media, true) {
		return "", domain.ErrAvatarNotFound
	}
	if assigned {
		if row.Avatar == nil {
			return "", domain.ErrAvatarNotFound
		}
		id, err := uuid.Parse(*row.Avatar)
		if err != nil || id.String() != file {
			return "", domain.ErrAvatarNotFound
		}
	}
	return row.Tenant, nil
}

func (s *Store) Workspaces(ctx context.Context, account string) ([]domain.Workspace, error) {
	rows, err := sqlc.New(s.pool).ListWorkspaces(ctx, account)
	if err != nil {
		return nil, err
	}
	all := make([]domain.Workspace, 0, len(rows))
	for _, r := range rows {
		all = append(all, workspace(sqlc.ActiveWorkspaceRow(r)))
	}
	return all, nil
}

func (s *Store) Credentials(ctx context.Context, id string) (domain.LoginAccount, error) {
	row, err := sqlc.New(s.pool).Credentials(ctx, id)
	return domain.LoginAccount{ID: id, Digest: row.Digest, Salt: row.Salt}, notFound(err, domain.ErrSession)
}
func (s *Store) ChangePassword(ctx context.Context, id, previous, digest, salt string) error {
	n, err := sqlc.New(s.pool).ChangePassword(ctx, sqlc.ChangePasswordParams{Account: id, Previous: previous, Digest: digest, Salt: salt})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrLogin
	}
	return nil
}

func (s *Store) Initialize(ctx context.Context, actor domain.ConsoleSubject, lang, zone, code string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		n, err := q.InitializeAccount(ctx, sqlc.InitializeAccountParams{Account: actor.AccountID, Language: lang, Zone: zone})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.Reject(400, "account_already_inited", "The account has been initialized. Please refresh the page.")
		}
		if code != "" {
			n, err = q.ConsumeInvitationCode(ctx, sqlc.ConsumeInvitationCodeParams{Tenant: actor.ID, Account: actor.AccountID, Code: code})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.Reject(400, "invalid_invitation_code", "Invalid invitation code.")
			}
		}
		return nil
	})
}

func (s *Store) AllWorkspaces(ctx context.Context, page, limit int) ([]domain.WorkspaceEntry, int64, error) {
	var total int64
	data := make([]domain.WorkspaceEntry, 0, limit)
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		if total, err = q.CountAllWorkspaces(ctx); err != nil {
			return err
		}
		rows, err := q.AllWorkspaces(ctx, sqlc.AllWorkspacesParams{PageSize: int32(limit), PageOffset: int32((page - 1) * limit)})
		if err != nil {
			return err
		}
		for _, row := range rows {
			data = append(data, domain.WorkspaceEntry{ID: row.ID, Name: row.Name, Status: row.Status, CreatedAt: row.CreatedAt.Time.Unix()})
		}
		return nil
	})
	return data, total, err
}

func (s *Store) RefreshAccount(ctx context.Context, id string) error {
	status, err := s.SessionStatus(ctx, id)
	if err != nil {
		return err
	}
	switch status {
	case "banned":
		return domain.ErrBanned
	case "active", "uninitialized":
		return sqlc.New(s.pool).TouchAccount(ctx, id)
	default:
		return domain.ErrRefreshAccount
	}
}

func (s *Store) CommunityInstance(ctx context.Context) (domain.Instance, error) {
	q := sqlc.New(s.pool)
	row, err := q.CommunityInstance(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Instance{}, nil
	}
	if err != nil {
		return domain.Instance{}, err
	}
	if row.Instance == "" {
		row.Instance, err = q.AssignInstance(ctx, sqlc.AssignInstanceParams{Version: row.Version, Instance: uuid.NewString()})
		if err != nil {
			return domain.Instance{}, err
		}
	}
	return domain.Instance{ID: row.Instance, Version: row.Version, Setup: row.SetupAt.Time, Installed: row.Reported, Heartbeat: row.LastHeartbeatAt.Time}, nil
}
func (s *Store) RecordInstanceEvent(ctx context.Context, v domain.Instance, install bool, at time.Time) error {
	return sqlc.New(s.pool).RecordInstanceEvent(ctx, sqlc.RecordInstanceEventParams{Version: v.Version, Instance: v.ID, Install: install, At: pgtype.Timestamp{Time: at.UTC(), Valid: true}})
}
