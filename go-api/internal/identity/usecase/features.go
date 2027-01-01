package usecase

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type fields = map[string]any

func license(info fields) string {
	raw := info["License"]
	if raw == nil {
		return "none"
	}
	data, ok := raw.(map[string]any)
	if !ok {
		return "inactive"
	}
	status, _ := data["status"].(string)
	switch status {
	case "none", "active", "expiring", "expired", "lost":
		return status
	}
	return "inactive"
}

func (c *Console) CheckLicense(ctx context.Context) error {
	if !c.Config.EnterpriseEnabled {
		return nil
	}
	info, err := c.Enterprise.SystemInfo(ctx)
	if err != nil {
		return err
	}
	switch license(info) {
	case "inactive", "expired", "lost":
		return domain.Reject(401, "unauthorized_and_force_logout", "Your license is invalid. Please contact your administrator.")
	}
	return nil
}

func protocol(value any) any {
	switch value {
	case "saml", "oidc", "oauth2":
		return value
	}
	return nil
}

func (c *Console) SystemFeatures(ctx context.Context) (fields, error) {
	cfg := c.Config
	web := cfg.AppWebURL
	if web == "" {
		web = cfg.ConsoleWebURL
	}
	enterprise := cfg.EnterpriseEnabled
	info, err := c.Enterprise.SystemInfo(ctx)
	if err != nil {
		return nil, err
	}
	branding, _ := info["Branding"].(map[string]any)
	webAuth, _ := info["WebAppAuth"].(map[string]any)
	text := func(key string) string { v, _ := branding[key].(string); return v }
	flag := func(key string, fallback bool) bool {
		v, present := info[key]
		if !present {
			return fallback
		}
		b, _ := v.(bool)
		return b
	}
	scope, market := "all", false
	if raw, ok := info["PluginInstallationPermission"]; ok {
		policy, _ := raw.(map[string]any)
		var ok bool
		scope, _ = policy["pluginInstallationScope"].(string)
		market, ok = policy["restrictToMarketplaceOnly"].(bool)
		if !ok || scope != "all" && scope != "official_and_specific_partners" && scope != "official_only" && scope != "none" {
			scope, market = "none", true
		}
	}
	return fields{
		"deployment_edition": cfg.Edition, "agent_tracing_api_collection_enabled": cfg.Trace,
		"enable_app_deploy":                flag("EnableAppDeploy", false),
		"sso_enforced_for_signin":          flag("SSOEnforcedForSignin", false),
		"sso_enforced_for_signin_protocol": protocol(info["SSOEnforcedForSigninProtocol"]),
		"enable_marketplace":               cfg.Marketplace,
		"enable_email_code_login":          flag("EnableEmailCodeLogin", cfg.CodeLogin),
		"enable_email_password_login":      flag("EnableEmailPasswordLogin", cfg.PasswordLogin),
		"enable_social_oauth_login":        cfg.SocialLogin,
		"is_allow_register":                flag("IsAllowRegister", cfg.AllowRegister), "is_email_setup": cfg.MailConfigured,
		"license": fields{"status": license(info)},
		"branding": fields{"enabled": enterprise, "application_title": text("applicationTitle"),
			"login_page_logo": text("loginPageLogo"), "workspace_logo": text("workspaceLogo"), "favicon": text("favicon")},
		"webapp_auth": fields{
			"enabled": enterprise, "allow_sso": webAuth["allowSso"] == true,
			"sso_config":                 fields{"protocol": protocol(info["SSOEnforcedForWebProtocol"])},
			"allow_email_code_login":     webAuth["allowEmailCodeLogin"] == true,
			"allow_email_password_login": webAuth["allowEmailPasswordLogin"] == true, "allow_public_access": cfg.PublicAccess,
		},
		"plugin_installation_permission": fields{"plugin_installation_scope": scope, "restrict_to_marketplace_only": market},
		"enable_change_email":            !enterprise && cfg.ChangeEmail, "enable_creators_platform": cfg.Creators,
		"enable_explore_banner": cfg.BillingEnabled && cfg.ExploreBanner, "enable_learn_app": cfg.LearnApp,
		"enable_step_by_step_tour": cfg.Tour, "rbac_enabled": cfg.RBACEnabled, "webapp_url": strings.TrimRight(web, "/"),
	}, nil
}

func (c *Console) WorkspaceFeatures(ctx context.Context, tenant string) (fields, error) {
	cfg := c.Config
	e, err := c.SaaS.Subscription(ctx, tenant, true)
	if err != nil {
		return nil, err
	}
	meters, err := c.SaaS.Meters(ctx, tenant)
	if err != nil {
		return nil, err
	}
	info, err := c.Enterprise.WorkspaceInfo(ctx, tenant)
	if err != nil {
		return nil, err
	}
	members := fields{"enabled": false, "size": 0, "limit": 0}
	if m, ok := info["WorkspaceMembers"].(map[string]any); ok {
		members = fields{"enabled": m["enabled"], "size": m["used"], "limit": m["limit"]}
	}
	interval, _ := e.Subscription["interval"].(string)
	education, _ := e.Subscription["education"].(bool)
	paid := !cfg.BillingEnabled || e.Plan != "sandbox"
	var depth any
	if v, ok := e.Limits["workflow_max_tree_depth"]; ok {
		depth = v
	}
	meter := func(key string) any {
		if !cfg.BillingEnabled {
			return commercial.Meter{Limit: -1, ResetDate: -1}
		}
		if m, ok := meters[key]; ok {
			return m
		}
		return nil
	}
	return fields{
		"billing":      fields{"subscription": fields{"plan": e.Plan, "interval": interval}},
		"education":    fields{"enabled": cfg.BillingEnabled && cfg.Education, "activated": education},
		"enable_skill": cfg.Skill, "enable_knowledge_fs": cfg.KnowledgeFS, "enable_file_scan": false,
		// The lightweight studio needs a classic editor to fall back to.
		"enable_workflow_v2_studio":  c.Engines != nil,
		"enable_installed_apps":      false,
		"enable_external_agents":     false,
		"enable_api_based_extension": false,
		"enable_annotation_reply":    false,
		"enable_snippets":            false,
		"enable_app_audio_toggles":   false,
		"enable_completion_create":   false,
		"app_tracing_providers":      []string{"langfuse", "langsmith"},
		"workflow_max_tree_depth":    depth, "workflow_collaboration_enabled": false,
		"workflow_collaboration_upgrade_available": false, "workflow_point_and_talk_enabled": cfg.PointAndTalk,
		"evaluation_enabled":           false,
		"evaluation_upgrade_available": false, "members": e.Quotas["members"], "apps": e.Quotas["apps"],
		"documents_upload_quota":   e.Quotas["documents_upload_quota"],
		"can_replace_logo":         c.canReplaceLogo(e),
		"webapp_copyright_enabled": cfg.EnterpriseEnabled || cfg.BillingEnabled && paid,
		"workspace_members":        members, "is_allow_transfer_workspace": paid,
		"trigger_event": meter(commercial.Trigger), "api_rate_limit": meter(commercial.Workflow), "app_runs": meter("app_runs"),
		"human_input_email_delivery_enabled": paid, "im_centrally_managed": cfg.EnterpriseEnabled,
		"agent_preview_enabled":                cfg.EnterpriseEnabled || cfg.BillingEnabled,
		"plugin_local_package_install_enabled": paid, "plugin_github_install_enabled": paid, "plugin_debug_enabled": paid,
		"end_user_auth_enabled": cfg.EndUserAuth, "webapp_account_login_enabled": cfg.WebappAccountLogin,
		"workflow_agent_text_variable_character_limit": 4000,
		// Preserve the disabled fields expected by the unchanged Console.
		"model_load_balancing_enabled": false, "knowledge_pipeline": fields{"publish_enabled": false},
		"annotation_quota_limit": commercial.Quota{},
	}, nil
}

// WorkspaceCredits is a display snapshot. The full workspace response also
// uses subscription entitlements for branding, so it requires a valid reply.
func (c *Console) WorkspaceCredits(ctx context.Context, tenant string, requireSubscription bool) (commercial.TenantEntitlements, *commercial.Balance, error) {
	if !c.Config.BillingEnabled {
		return commercial.TenantEntitlements{}, nil, nil
	}
	ent, err := c.SaaS.Subscription(ctx, tenant, true)
	if err != nil {
		if !requireSubscription && errors.Is(err, commercial.ErrBillingUnavailable) {
			return commercial.TenantEntitlements{}, nil, nil
		}
		return commercial.TenantEntitlements{}, nil, err
	}
	balance, err := c.SaaS.Balance(ctx, tenant, ent.CreditBucket())
	if errors.Is(err, commercial.ErrBillingUnavailable) {
		return ent, nil, nil
	}
	if err != nil {
		return ent, nil, err
	}
	return ent, &balance, nil
}

func (c *Console) Summary(ctx context.Context, s domain.ConsoleSubject, full bool) (fields, error) {
	data := fields{"id": s.ID, "name": s.Name, "role": s.Role, "plan": nil, "credits": nil}
	if full {
		delete(data, "credits")
		data["status"] = s.Status
		data["created_at"] = s.CreatedAt
		for _, k := range []string{"in_trial", "trial_end_reason", "custom_config", "trial_credits", "trial_credits_used", "trial_credits_exhausted_at", "next_credit_reset_date"} {
			data[k] = nil
		}
	}
	ent, balance, err := c.WorkspaceCredits(ctx, s.ID, full)
	if err != nil {
		return nil, err
	}
	if full && c.canReplaceLogo(ent) {
		privileged, err := c.Accounts.HasWorkspaceManager(ctx, s.ID)
		if err != nil {
			return nil, err
		}
		if privileged {
			data["custom_config"], err = c.WorkspaceBrand(s)
			if err != nil {
				return nil, err
			}
		}
	}
	if ent.Plan == "" {
		return data, nil
	}
	data["plan"] = ent.Plan
	if full {
		data["next_credit_reset_date"] = ent.NextCreditResetDate
	}
	if balance == nil {
		return data, nil
	}
	if full {
		data["trial_credits"] = balance.Quota
		data["trial_credits_used"] = balance.Usage
		data["trial_credits_exhausted_at"] = balance.ExhaustionTime()
	} else {
		data["credits"] = balance.Remaining()
	}
	return data, nil
}

func (c *Console) ListWorkspaces(ctx context.Context, s domain.ConsoleSubject) ([]fields, error) {
	workspaces, err := c.Accounts.Workspaces(ctx, s.AccountID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(workspaces))
	for idx, w := range workspaces {
		ids[idx] = w.ID
	}
	plans, err := c.SaaS.Plans(ctx, ids)
	if err != nil {
		return nil, err
	}
	list := make([]fields, 0, len(workspaces))
	for _, ws := range workspaces {
		list = append(list, fields{"id": ws.ID, "name": ws.Name, "status": ws.Status, "plan": plans[ws.ID],
			"created_at": ws.CreatedAt, "last_opened_at": ws.LastOpened, "current": ws.ID == s.ID})
	}
	return list, nil
}

func (c *Console) canReplaceLogo(e commercial.TenantEntitlements) bool {
	return c.Config.ReplaceLogo && !c.Config.BillingEnabled || e.FeatureFlags["can_replace_logo"]
}

func (c *Console) RequireWorkspaceCustom(ctx context.Context, tenant string) error {
	if c.Config.Edition != "CLOUD" {
		return nil
	}
	ent, err := c.SaaS.Subscription(ctx, tenant, true)
	if err != nil {
		return err
	}
	if !c.canReplaceLogo(ent) {
		return domain.Reject(403, "forbidden", "The workspace custom feature has reached the limit of your subscription.")
	}
	return nil
}

func (c *Console) WorkspaceBrand(s domain.ConsoleSubject) (domain.WorkspaceBrand, error) {
	brand, err := s.Brand()
	if err != nil {
		return domain.WorkspaceBrand{}, err
	}
	if brand.Logo != nil && *brand.Logo != "" {
		url := strings.TrimRight(cmp.Or(c.Config.FilesURL, c.Config.ConsoleAPIURL), "/") + "/files/workspaces/" + s.ID + "/webapp-logo"
		brand.Logo = &url
	} else {
		brand.Logo = nil
	}
	return brand, nil
}

func (c *Console) WorkspacePermission(ctx context.Context, tenant string) (fields, error) {
	if c.Config.Edition != "ENTERPRISE" {
		return nil, domain.Reject(404, "not_found", "Not Found")
	}
	p, err := c.Enterprise.WorkspacePolicy(ctx, tenant)
	if err != nil {
		return nil, err
	}
	if p.Tenant != tenant {
		return nil, domain.ErrUnavailable
	}
	return fields{"workspace_id": tenant, "allow_member_invite": p.AllowInvite, "allow_owner_transfer": p.AllowTransfer}, nil
}
