import type { IntegrationSection } from '@/app/components/integrations/routes'
import { useQuery } from '@tanstack/react-query'
import { parseAsStringLiteral, useQueryState } from 'nuqs'
import {
  INTEGRATION_SECTION_VALUES,
  sectionByToolCategory,
  TOOL_CATEGORY_VALUES,
} from '@/app/components/integrations/routes'
import { useFileScanEnabled } from '@/features/file-scan/provider-types'
import { workspaceFeatureOptions } from '@/service/workspace-features'

const parseAsIntegrationSection = parseAsStringLiteral(INTEGRATION_SECTION_VALUES)
const parseAsToolCategory = parseAsStringLiteral(TOOL_CATEGORY_VALUES)

export function useIntegrationSection(routeSection?: IntegrationSection) {
  const [sectionParam] = useQueryState('section', parseAsIntegrationSection)
  const [categoryParam] = useQueryState('category', parseAsToolCategory)

  const { data: extensionsEnabled } = useQuery(
    workspaceFeatureOptions('enable_api_based_extension'),
  )
  const fileScanEnabled = useFileScanEnabled()
  const section =
    routeSection ??
    sectionParam ??
    (categoryParam ? sectionByToolCategory[categoryParam] : 'provider')

  if (section === 'custom-endpoint' && !extensionsEnabled) return 'provider'
  // The malware scanners section does not exist while the workspace has the feature turned off.
  return section === 'file-scan' && !fileScanEnabled ? 'provider' : section
}
