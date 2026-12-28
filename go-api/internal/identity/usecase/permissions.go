package usecase

import (
	"context"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// Built-in snapshots follow api/services/rbac/builtin.py. A permission
// name alone never installs a corresponding feature or HTTP route.
var builtin = map[string]struct{ workspace, app, dataset, agent string }{
	"owner": {
		workspace: `
        skill.view skill.edit skill.publish skill.delete workspace.member.manage
        workspace.role.manage contact.view contact.manage channel.manage data_source.manage
        api_extension.manage customization.manage plugin.install plugin.plugin_preferences
        plugin.model_config plugin.delete plugin.debug credential.use credential.create
        credential.manage app.acl.preview app_library.access app.create_and_management
        app.tag.manage dataset.acl.preview dataset.create_and_management dataset.tag.manage
        dataset.external.connect dataset.api_key.manage snippets.create_and_modify
        snippets.management tool.manage mcp.manage agent.create agent.tag.manage agent.acl.preview
        agent.acl.access_point_view`,
		app: `
        app.acl.preview app.acl.view_layout app.acl.test_and_run app.acl.edit
        app.acl.import_export_dsl app.acl.delete app.acl.release_and_version app.acl.monitor
        app.acl.access_config app.acl.tracing_config app.acl.log_and_annotation
        app.acl.access_point_manage app.acl.access_point_view`,
		dataset: `
        dataset.acl.preview dataset.acl.readonly dataset.acl.edit dataset.acl.import_export_dsl
        dataset.acl.pipeline_test dataset.acl.document_download dataset.acl.retrieval_recall
        dataset.acl.use dataset.acl.delete_file dataset.acl.pipeline_release dataset.acl.delete
        dataset.acl.access_config dataset.api_key.manage`,
		agent: `
        agent.acl.preview agent.acl.edit agent.acl.test_and_run agent.acl.release_and_version
        agent.acl.access_point_view agent.acl.access_point_manage agent.acl.log_manage
        agent.acl.monitor agent.acl.access_config agent.acl.import_export_dsl agent.acl.delete`,
	},
	"admin": {
		workspace: `
        skill.view skill.edit skill.publish skill.delete workspace.member.manage
        workspace.role.manage contact.view contact.manage channel.manage data_source.manage
        api_extension.manage customization.manage plugin.install plugin.plugin_preferences
        plugin.model_config plugin.delete plugin.debug credential.use credential.create
        credential.manage app_library.access app.create_and_management app.tag.manage
        dataset.create_and_management dataset.tag.manage dataset.external.connect
        dataset.api_key.manage snippets.create_and_modify snippets.management tool.manage
        mcp.manage agent.create agent.tag.manage agent.acl.preview agent.acl.access_point_view`,
		app: `
        app.acl.preview app.acl.view_layout app.acl.test_and_run app.acl.edit
        app.acl.import_export_dsl app.acl.delete app.acl.release_and_version app.acl.monitor
        app.acl.access_config app.acl.access_config app.acl.tracing_config
        app.acl.log_and_annotation app.acl.access_point_manage app.acl.access_point_view`,
		dataset: `
        dataset.acl.preview dataset.acl.readonly dataset.acl.edit dataset.acl.import_export_dsl
        dataset.acl.pipeline_test dataset.acl.document_download dataset.acl.retrieval_recall
        dataset.acl.use dataset.acl.delete_file dataset.acl.pipeline_release dataset.acl.delete
        dataset.acl.access_config dataset.api_key.manage`,
		agent: `
        agent.acl.preview agent.acl.edit agent.acl.test_and_run agent.acl.release_and_version
        agent.acl.access_point_view agent.acl.access_point_manage agent.acl.log_manage
        agent.acl.monitor agent.acl.access_config agent.acl.import_export_dsl agent.acl.delete`,
	},
	"editor": {
		workspace: `
        skill.view skill.edit skill.publish skill.delete api_extension.manage plugin.install
        credential.use app_library.access app.create_and_management app.tag.manage
        dataset.create_and_management dataset.tag.manage dataset.external.connect
        snippets.create_and_modify tool.manage agent.create agent.tag.manage agent.acl.preview
        agent.acl.access_point_view`,
		app: `
        app.acl.preview app.acl.view_layout app.acl.test_and_run app.acl.edit
        app.acl.import_export_dsl app.acl.delete app.acl.release_and_version app.acl.monitor
        app.acl.log_and_annotation app.acl.access_config app.acl.access_point_manage
        app.acl.access_point_view`,
		dataset: `
        dataset.acl.preview dataset.acl.readonly dataset.acl.edit dataset.acl.import_export_dsl
        dataset.acl.pipeline_test dataset.acl.document_download dataset.acl.retrieval_recall
        dataset.acl.use dataset.acl.delete_file dataset.acl.pipeline_release`,
		agent: `
        agent.acl.preview agent.acl.edit agent.acl.test_and_run agent.acl.release_and_version
        agent.acl.access_point_view agent.acl.access_point_manage agent.acl.log_manage
        agent.acl.monitor agent.acl.access_config agent.acl.import_export_dsl agent.acl.delete`,
	},
	"normal": {
		workspace: `
        skill.view api_extension.manage plugin.install credential.use app_library.access
        agent.acl.preview agent.acl.access_point_view`,
		app: `
        app.acl.monitor app.acl.access_point_view`,
		agent: `
        agent.acl.preview agent.acl.access_point_view`,
	},
	"dataset_operator": {
		workspace: `
        skill.view plugin.install dataset.create_and_management dataset.external.connect
        agent.acl.preview agent.acl.access_point_view`,
		app: `
        app.acl.access_point_view`,
		dataset: `
        dataset.acl.readonly dataset.acl.edit dataset.acl.import_export_dsl
        dataset.acl.pipeline_test dataset.acl.document_download dataset.acl.retrieval_recall
        dataset.acl.use dataset.acl.delete_file dataset.acl.pipeline_release`,
		agent: `
        agent.acl.preview agent.acl.access_point_view`,
	},
}

func (c *Console) Permissions(ctx context.Context, s domain.ConsoleSubject, target commercial.Resources) (commercial.Permissions, error) {
	if c.Config.RBACEnabled {
		return c.Enterprise.Permissions(ctx, s.ID, s.AccountID, target)
	}
	keys := builtin[s.Role]
	resource := func(raw string) commercial.ResourcePermissions {
		return commercial.ResourcePermissions{Default: strings.Fields(raw), Overrides: []commercial.Override{}}
	}
	return commercial.Permissions{Workspace: commercial.PermissionSet{Keys: strings.Fields(keys.workspace)}, App: resource(keys.app), Dataset: resource(keys.dataset), Agent: resource(keys.agent)}, nil
}
