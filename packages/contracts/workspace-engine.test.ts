import { describe, expect, it } from 'vite-plus/test'
import { zGetFeaturesResponse } from './generated/api/console/features/zod.gen.ts'
import {
  zWorkspaceEngineChoice,
  zWorkspaceEnginePreference,
} from './generated/api/console/workspaces/zod.gen.ts'

const original = {
  end_user_auth_enabled: false,
  webapp_account_login_enabled: false,
  workflow_agent_text_variable_character_limit: 4000,
  workflow_max_tree_depth: null,
}
const workspace_id = 'a1f9d1cd-4e5a-4324-9db4-6b247a24d122'

describe('Workspace engine compatibility', () => {
  it('preserves explicit flags and does not inject defaults into the classic response', () => {
    const flags = {
      enable_workflow_v2_studio: true,
      enable_installed_apps: false,
      enable_external_agents: false,
      enable_api_based_extension: false,
      enable_annotation_reply: false,
      enable_snippets: false,
      enable_app_audio_toggles: false,
      enable_completion_create: false,
      app_tracing_providers: ['langfuse', 'langsmith'],
    }
    const classic = zGetFeaturesResponse.parse(original)
    for (const name of Object.keys(flags)) expect(classic).not.toHaveProperty(name)
    expect(zGetFeaturesResponse.parse({ ...original, ...flags })).toMatchObject(flags)
  })

  it('requires a workspace and a valid engine and keeps the effective choice separate', () => {
    expect(zWorkspaceEngineChoice.safeParse({ engine: 'go' }).success).toBe(false)
    expect(zWorkspaceEngineChoice.safeParse({ workspace_id, engine: 'other' }).success).toBe(false)
    const forced = {
      workspace_id,
      engine: 'python',
      source: 'override',
      preference: 'go',
      pending_approvals: 2,
    }
    expect(zWorkspaceEnginePreference.parse(forced)).toEqual(forced)
    expect(zWorkspaceEnginePreference.safeParse({ ...forced, pending_approvals: -1 }).success).toBe(
      false,
    )
  })
})
