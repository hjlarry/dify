import { useQuery } from '@tanstack/react-query'
import { consoleQuery } from '@/service/console'
import { workspaceFeatureOptions } from '@/service/workspace-features'

// A runtime may omit the entire API. The API's own enabled flag only controls execution.
export function useExternalAgentCapabilities(requested = true) {
  const feature = useQuery({
    ...workspaceFeatureOptions('enable_external_agents'),
    enabled: requested,
  })
  const supported = requested && feature.data === true
  const capabilities = useQuery(
    consoleQuery.externalAgents.capabilities.get.queryOptions({ enabled: supported }),
  )
  return {
    supported,
    data: supported ? capabilities.data : undefined,
    isPending: requested && (feature.isPending || (supported && capabilities.isPending)),
  }
}
