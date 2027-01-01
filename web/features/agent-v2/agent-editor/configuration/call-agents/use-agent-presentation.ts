import type { CallTargetIdentity } from '@dify/contracts/api/console/agent/types.gen'
import { skipToken, useQuery } from '@tanstack/react-query'
import { toExternalAgentListItem } from '@/features/agent-v2/external-agent/model'
import { consoleQuery } from '@/service/console'
import { workspaceFeatureOptions } from '@/service/workspace-features'

export function useCallAgentPresentation({ kind, id }: CallTargetIdentity, name?: string | null) {
  // The candidate catalog owns eligibility. Roster reads only supply presentation details.
  const native = useQuery(
    consoleQuery.agent.inviteOptions.get.queryOptions({
      input: kind === 'dify' && name ? { query: { keyword: name } } : skipToken,
      select: (roster) => roster.data.find((agent) => agent.id === id),
      meta: { errorToast: false },
    }),
  ).data
  const { data: supported } = useQuery(workspaceFeatureOptions('enable_external_agents'))
  const external = useQuery(
    consoleQuery.externalAgents.byAgentId.get.queryOptions({
      input: supported && kind === 'external' && name ? { params: { agent_id: id } } : skipToken,
      select: ({ asset }) => toExternalAgentListItem(asset),
      meta: { errorToast: false },
    }),
  ).data

  return {
    role: native?.role || external?.role,
    icon: native ? { ...native, icon_url: native.icon } : external?.icon,
  }
}
