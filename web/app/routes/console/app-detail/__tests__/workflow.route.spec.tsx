import { act, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Suspense, use } from 'react'
import { SchematicModeContext } from '@/app/components/workflow/schematic/context'
import { seedFeatures } from '@/test/console/query-data'
import { renderWithConsoleQuery } from '@/test/console/render'
import { createTestNavigation } from '@/test/navigation'
import { Component as WorkflowRoute } from '../workflow.route'

vi.mock('@/app/components/workflow-app', () => ({
  default: function Editor() {
    const schematic = use(SchematicModeContext)
    return <input aria-label={schematic ? 'Logic editor' : 'Classic editor'} />
  },
}))

// spec: workspace-engine-selection/keep-editing-during-a-version-switch
it.each([
  { initial: true, current: 'Logic editor', next: 'Classic editor' },
  { initial: false, current: 'Classic editor', next: 'Logic editor' },
])(
  'preserves edits in the $current when another manager switches versions',
  async ({ initial, current, next }) => {
    const user = userEvent.setup()
    const { NavigationProvider, navigate } = createTestNavigation({
      url: '/app/first/workflow',
      params: { appId: 'first' },
    })
    const { queryClient } = renderWithConsoleQuery(
      <NavigationProvider>
        <Suspense>
          <WorkflowRoute />
        </Suspense>
      </NavigationProvider>,
      { features: { enable_workflow_v2_studio: initial } },
    )
    const editor = await screen.findByRole('textbox', { name: current })
    await user.type(editor, 'unsaved prompt')
    expect(screen.queryByText('workflow.studioV2.versionChanged')).not.toBeInTheDocument()

    act(() => {
      seedFeatures(queryClient, { enable_workflow_v2_studio: !initial })
    })
    expect(await screen.findByText('workflow.studioV2.versionChanged')).toBeVisible()
    expect(screen.getByRole('button', { name: 'workflow.collaboration.reloadPage' })).toBeEnabled()
    expect(screen.getByRole('textbox', { name: current })).toHaveValue('unsaved prompt')

    act(() => navigate('/app/second/workflow', { params: { appId: 'second' } }))
    expect(await screen.findByRole('textbox', { name: next })).toHaveValue('')
    expect(screen.queryByText('workflow.studioV2.versionChanged')).not.toBeInTheDocument()
  },
)
