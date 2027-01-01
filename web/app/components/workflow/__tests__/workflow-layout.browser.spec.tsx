import type { ReactNode } from 'react'
import type { Edge, Node } from '../types'
import { NuqsTestingAdapter } from 'nuqs/adapters/testing'
import { page, userEvent } from 'vite-plus/test/browser'
import { EventEmitterContextProvider } from '@/context/event-emitter-provider'
import { consoleQuery } from '@/service/console'
import { TEST_APP_ID } from '@/test/console/ids'
import { createDefaultModelFixture } from '@/test/console/model-provider'
import { createConsoleQueryWrapper } from '@/test/console/query-data'
import { setupFakeApi } from '@/test/fake-api'
import { createTestNavigation } from '@/test/navigation'
import { Workflow } from '..'
import DatasetsDetailProvider from '../datasets-detail-store/provider'
import ScrollToSelectedNodeButton from '../header/scroll-to-selected-node-button'
import codeNode from '../nodes/code/default'
import llmNode from '../nodes/llm/default'
import Panel from '../panel'
import conditional from '../schematic/__tests__/fixtures/conditional.json'
import iteration from '../schematic/__tests__/fixtures/iteration.json'
import { SchematicModeContext } from '../schematic/context'
import { BlockEnum, ControlMode, PromptRole } from '../types'
import { toGraphEdges, toGraphNodes } from '../utils/published-workflow'
import { initialEdges, initialNodes } from '../utils/workflow-init'
import { CanvasNodesCatalogProbe } from './canvas-nodes-catalog-probe'
import {
  createNode,
  createNodeTracing,
  createStartNode,
  createWorkflowRunningData,
} from './fixtures'
import { renderWorkflowBrowserComponent } from './workflow-browser-test-env'

const fake = setupFakeApi({
  console: {
    apps: {
      byAppId: {
        workflow: {
          comments: { get: () => ({ data: [] }), mentionUsers: { get: () => ({ users: [] }) } },
        },
        workflows: {
          defaultWorkflowBlockConfigs: {
            byBlockType: {
              get: ({ params }) =>
                params.block_type === BlockEnum.LLM ? llmNode.defaultValue : codeNode.defaultValue,
            },
          },
          draft: { variables: { get: () => ({ items: [], total: 0 }) } },
        },
      },
    },
    workspaces: {
      current: {
        agentProviders: { get: () => [] },
        defaultModel: { get: () => ({ data: null }) },
        modelProviders: { get: () => ({ data: [] }) },
        models: { modelTypes: { byModelType: { get: () => ({ data: [] }) } } },
      },
    },
  },
})

async function renderEditor({
  mode = 'workflow',
  viewportWidth = 1400,
  nodes = [],
  edges = [],
  schematic = false,
  queryClient,
  children,
}: {
  queryClient?: ReturnType<typeof createConsoleQueryWrapper>['queryClient']
  mode?: 'workflow' | 'advanced-chat'
  viewportWidth?: number
  nodes?: Node[]
  edges?: Edge[]
  schematic?: boolean
  children?: ReactNode
} = {}) {
  const { NavigationProvider } = createTestNavigation({ url: `/app/${TEST_APP_ID}/workflow` })
  await page.viewport(viewportWidth, 760)
  const editor = (
    <DatasetsDetailProvider nodes={nodes}>
      <Workflow
        nodes={nodes}
        edges={edges}
        viewport={{ x: 0, y: 0, zoom: 1 }}
        sidePanel={
          <Panel
            components={{
              right: nodes.length ? undefined : (
                <aside style={{ width: 'clamp(520px, 45vw, 540px)' }} />
              ),
            }}
          />
        }
      >
        {children}
      </Workflow>
    </DatasetsDetailProvider>
  )
  const screen = await renderWorkflowBrowserComponent(
    <NavigationProvider>
      <NuqsTestingAdapter>
        <EventEmitterContextProvider>
          <SchematicModeContext value={schematic}>
            <div style={{ width: '100vw', height: '100vh' }}>{editor}</div>
          </SchematicModeContext>
        </EventEmitterContextProvider>
      </NuqsTestingAdapter>
    </NavigationProvider>,
    {
      queryClient,
      resource: {
        kind: 'app',
        appId: TEST_APP_ID,
        mode,
        collaborationEnabled: !nodes.length,
      },
      initialStoreState: {
        controlMode: nodes.length ? ControlMode.Pointer : ControlMode.Comment,
        environmentVariables: [
          {
            id: 'layout-variable',
            name: 'LAYOUT_VARIABLE',
            value: 'value',
            value_type: 'string',
            description: '',
          },
        ],
      },
      historyStore: { nodes, edges },
    },
  )
  // Even a toolbar-only test must let the mount request reach this test's fake before teardown.
  await expect
    .poll(() => fake.console.apps.byAppId.workflows.draft.variables.get.mock.calls.length)
    .toBeGreaterThan(0)
  return screen
}

it('keeps Point and Talk visible and unavailable in comment mode', async () => {
  const screen = await renderEditor({})
  const toggle = screen.getByRole('button', { name: 'workflow.pointAndTalk.label' })
  await expect.element(toggle).toBeVisible()
  await expect.element(toggle).toHaveAttribute('aria-disabled', 'true')
})

// spec: workflow-point-and-talk/type-without-speech-recognition
it.each(['workflow', 'advanced-chat'] as const)(
  'accepts typed instructions on the %s canvas without a speech model',
  async (mode) => {
    const screen = await renderEditor({
      mode,
      nodes: [createNode({ id: 'start', data: { type: BlockEnum.Start, variables: [] } })],
    })
    const toggle = screen.getByRole('button', { name: 'workflow.pointAndTalk.label' })
    await toggle.click()
    const picker = screen.getByRole('button', { name: 'workflow.pointAndTalk.textHint' })
    await expect.element(picker).toHaveFocus()
    await userEvent.keyboard('{Enter}')
    const input = screen.getByRole('textbox', {
      name: 'workflowGenerator.workflowGenerator.instruction',
    })
    await expect.element(input).toHaveFocus()
    await expect.element(picker).toBeDisabled()
    await input.fill('Add a search node')
    input
      .element()
      .dispatchEvent(
        new KeyboardEvent('keydown', { key: 'Escape', isComposing: true, bubbles: true }),
      )
    await expect.element(input).toHaveValue('Add a search node')
    await userEvent.keyboard('{Escape}')
    await expect.element(toggle).toHaveFocus()
  },
)

// spec: workflow-point-and-talk/open-voice-input-in-either-editor
it.each(['workflow', 'advanced-chat'] as const)(
  'opens voice input from the %s canvas',
  async (mode) => {
    const { queryClient } = createConsoleQueryWrapper({ appDslVersion: '0.6.0' })
    const screen = await renderEditor({
      queryClient,
      mode,
      nodes: [createNode({ id: 'start', data: { type: BlockEnum.Start, variables: [] } })],
    })
    queryClient.setQueryData(
      consoleQuery.workspaces.current.defaultModel.get.queryKey({
        input: { query: { model_type: 'speech2text' } },
      }),
      { data: createDefaultModelFixture({ model: 'whisper-1', model_type: 'speech2text' }) },
    )
    const button = screen.getByRole('button', { name: 'workflow.pointAndTalk.label' })
    await expect.element(button).toBeVisible()
    const note = screen.getByRole('button', { name: 'workflow.nodes.note.addNote' })
    const aiRect = button.element().getBoundingClientRect()
    const noteRect = note.element().getBoundingClientRect()
    expect(Math.abs(aiRect.left - noteRect.left)).toBeLessThan(3)
    expect(aiRect.top).toBeLessThan(noteRect.top)
    await button.click()
    await expect
      .element(screen.getByRole('status').filter({ hasText: 'workflow.pointAndTalk.hint' }))
      .toBeInTheDocument()
  },
)

it('scrolls to a node added outside the viewport after the canvas loads', async () => {
  const screen = await renderEditor({
    // Leave the Start node visible at the right edge so its successor lands off-screen.
    viewportWidth: 1200,
    nodes: [createStartNode({ position: { x: 930, y: 160 }, data: { variables: [] } })],
    children: (
      <div className="absolute top-4 left-1/2">
        <CanvasNodesCatalogProbe />
        <ScrollToSelectedNodeButton />
      </div>
    ),
  })
  const canvas = screen.getByRole('region', { name: 'app.types.workflow' })
  const add = canvas.getByRole('button', { name: 'workflow.common.addBlock' })
  await expect.element(add).toBeInTheDocument()
  add.element().focus()
  await userEvent.keyboard('{Enter}')
  await screen.getByRole('button', { name: 'workflow.blocks.code' }).click()

  const target = canvas.getByText('workflow.blocks.code', { exact: true })
  await expect.element(target).toBeInTheDocument()
  await expect.element(target).not.toBeInViewport()
  await screen.getByRole('button', { name: 'workflow.panel.scrollToSelectedNode' }).click()
  await expect.element(target).toBeInViewport({ ratio: 1 })
})

function renderSchematic(graph: typeof conditional | typeof iteration) {
  const nodes = toGraphNodes(graph)
  const edges = toGraphEdges(graph)
  return renderEditor({
    schematic: true,
    nodes: initialNodes(nodes, edges),
    edges: initialEdges(edges, nodes),
  })
}

// spec: workspace-engine-selection/work-directly-on-the-compact-canvas
it('uses equal cards on the editable canvas and routes the IF and ELSE arms in separate rows', async () => {
  const screen = await renderSchematic(conditional)
  const canvas = screen.getByRole('region', { name: 'app.types.workflow' })
  const card = (title: string) =>
    canvas
      .getByText(title, { exact: true })
      .element()
      .closest<HTMLElement>('[data-schematic-node]')!
  const box = (title: string) => card(title).getBoundingClientRect()
  await expect.element(canvas.getByText('IF/ELSE', { exact: true })).toBeVisible()
  await expect
    .poll(() => canvas.element().querySelectorAll('.react-flow__edge-path').length)
    .toBe(6)
  for (const node of conditional.nodes) {
    const step = card(node.data.title)
    expect([step.offsetWidth, step.offsetHeight]).toEqual([184, 64])
  }
  expect(box('LLM').left).toBeCloseTo(box('LLM 2').left)
  expect(box('LLM').bottom).toBeLessThan(box('LLM 2').top)
  expect(box('Template').top).toBeCloseTo(box('LLM').top)
  for (const path of canvas.element().querySelectorAll('.react-flow__edge-path'))
    expect(path.getAttribute('d')).not.toMatch(/[CQ]/)
  const labels = canvas.element().querySelector('.react-flow__edgelabel-renderer')
  expect(labels?.textContent).toContain('IF')
  expect(labels?.textContent).toContain('ELSE')
  expect(card('LLM').textContent).not.toContain('gpt-4o')
  await canvas.getByText('LLM', { exact: true }).click()
  await expect
    .element(screen.getByRole('region', { name: 'LLM workflow.panel.nodePanel', exact: true }))
    .toBeVisible()
})

// spec: workspace-engine-selection/trace-a-run-in-the-existing-editor
it('keeps the last result on each compact step while the test panel is open', async () => {
  const { store } = await renderSchematic(conditional)
  const trace = createWorkflowRunningData({
    tracing: [
      createNodeTracing({ node_id: conditional.nodes[0]!.id, status: 'succeeded' }),
      createNodeTracing({ node_id: conditional.nodes[1]!.id, status: 'running' }),
      createNodeTracing({ node_id: conditional.nodes[1]!.id, status: 'failed' }),
    ],
  })
  store.setState({ workflowRunningData: trace, showDebugAndPreviewPanel: true })
  const canvas = page.getByRole('region', { name: 'app.types.workflow' })
  const step = (title: string) =>
    canvas.getByText(title, { exact: true }).element().closest('[data-schematic-node]')
  await expect.poll(() => step('Start')?.getAttribute('data-status')).toBe('succeeded')
  expect(step('LLM')?.getAttribute('data-status')).toBe('failed')
  expect(step('LLM 2')?.hasAttribute('data-status')).toBe(false)
  store.setState({ showDebugAndPreviewPanel: false })
  await expect.poll(() => step('LLM')?.hasAttribute('data-status')).toBe(false)
})

it('allows undo and redo when dragging a step from the first grid row', async () => {
  const screen = await renderEditor({
    schematic: true,
    nodes: [
      createStartNode({ id: 'drag-start', position: { x: 0, y: 0 }, data: { variables: [] } }),
    ],
  })
  const canvas = screen.getByRole('region', { name: 'app.types.workflow' })
  const step = canvas.getByText('Start', { exact: true })
  const undo = screen.getByRole('button', { name: 'workflow.common.undo' })
  const redo = screen.getByRole('button', { name: 'workflow.common.redo' })
  await expect.element(step).toBeVisible()
  const top = () => step.element().getBoundingClientRect().top
  const start = top()
  await userEvent.dragAndDrop(step, canvas, { targetPosition: { x: 630, y: 540 } })
  await expect.element(undo).toBeEnabled()
  const moved = top()
  expect(moved).toBeGreaterThan(start + 40)
  await undo.click()
  await expect.poll(top).toBeCloseTo(start)
  await redo.click()
  await expect.poll(top).toBeCloseTo(moved)
})

// spec: workspace-engine-selection/inspect-and-edit-a-container
it('opens children only in the iteration dialog, with the regular node panel', async () => {
  const screen = await renderSchematic(iteration)
  const canvas = screen.getByRole('region', { name: 'app.types.workflow' })
  const container = canvas.getByText('Iteration', { exact: true })
  await expect.element(container).toBeVisible()
  expect(canvas.element().querySelectorAll('[data-schematic-node]')).toHaveLength(4)
  await expect.element(canvas.getByText('Template', { exact: true })).not.toBeInTheDocument()
  await container.click()
  const dialog = page.getByRole('dialog', { name: 'Iteration' })
  await expect.element(dialog).toBeVisible()
  await dialog.getByText('Template', { exact: true }).click()
  await expect
    .element(dialog.getByRole('region', { name: 'Template workflow.panel.nodePanel' }))
    .toBeVisible()
  // Moving focus in a modal can scroll the React Flow wrapper independently
  // of its viewport transform, pushing the first child into the top corner.
  const flow = dialog.getByTestId('rf__wrapper').element()
  flow.scrollBy(100, 100)
  expect([flow.scrollLeft, flow.scrollTop]).toEqual([0, 0])
  await dialog.getByRole('button', { name: 'workflow.common.configure' }).click()
  await expect
    .element(dialog.getByRole('region', { name: 'Iteration workflow.panel.nodePanel' }))
    .toBeVisible()
  await userEvent.keyboard('{Escape}')
  await expect.element(dialog).not.toBeInTheDocument()
  await expect.element(container).toBeVisible()
})

it.each([false, true])(
  'keeps the expanded LLM chat prompt editor visible inside the node panel (compact: %s)',
  async (schematic) => {
    const screen = await renderEditor({
      schematic,
      nodes: [
        createNode({
          id: 'review-llm',
          position: { x: 140, y: 140 },
          data: {
            ...llmNode.defaultValue,
            type: BlockEnum.LLM,
            title: 'Review LLM',
            model: {
              ...llmNode.defaultValue.model,
              provider: 'openai',
              name: 'gpt-4o',
              mode: 'chat',
            },
            prompt_template: [
              {
                id: 'sys-1',
                role: PromptRole.system,
                text: 'You are a helpful reviewer.',
              },
            ],
          },
        }),
      ],
    })

    await screen.getByText('Review LLM', { exact: true }).click()
    const panel = screen.getByRole('region', { name: 'Review LLM workflow.panel.nodePanel' })
    const settingsTabPanel = panel.getByRole('tabpanel')
    const expand = panel.getByRole('button', { name: 'share.chat.expand' })
    const collapse = panel.getByRole('button', { name: 'share.chat.collapse' })
    const promptText = panel.getByText('You are a helpful reviewer.', { exact: true })
    await expect.element(promptText).toBeVisible()
    await expand.click()
    await expect.element(collapse).toBeVisible()
    await expect.element(promptText).toBeVisible()

    await expect
      .poll(() => {
        const areaBounds = settingsTabPanel.element().getBoundingClientRect()
        const collapseBounds = collapse.element().getBoundingClientRect()
        const promptBounds = promptText.element().getBoundingClientRect()
        const editorBox = promptText.element().closest<HTMLElement>('[contenteditable="true"]')
        const editorHeight = editorBox?.parentElement?.getBoundingClientRect().height ?? 0
        return (
          editorHeight > 200 &&
          collapseBounds.top >= areaBounds.top &&
          collapseBounds.right <= areaBounds.right &&
          promptBounds.height > 0 &&
          promptBounds.top >= areaBounds.top &&
          promptBounds.bottom <= areaBounds.bottom
        )
      })
      .toBe(true)

    await collapse.click()
    await expect.element(expand).toBeVisible()
    await expect.element(promptText).toBeVisible()
  },
)

it('places comments in bottom-bar padding and keeps a mode button clickable over the draft', async () => {
  const screen = await renderEditor()
  const pointer = screen.getByRole('button', { name: 'workflow.common.pointerMode' })
  const pane = page.elementLocator(document.querySelector('.react-flow__pane')!)
  const canvas = pane.element().getBoundingClientRect()
  await pane.click({ position: { x: 180, y: canvas.height - 4 } })

  const marker = screen.getByRole('button', { name: 'workflow.keyboard.moveDraftComment' })
  await expect.element(marker).toBeVisible()
  const composer = screen.getByPlaceholder('workflowComments.comments.placeholder.add')
  await expect.element(composer).toHaveFocus()
  await userEvent.keyboard('{Escape}')
  await expect.element(marker).not.toBeInTheDocument()

  await pane.click({ position: { x: 180, y: 300 } })
  await expect.element(marker).toBeVisible()
  await userEvent.dragAndDrop(marker, pointer, {
    sourcePosition: { x: 12, y: 12 },
    targetPosition: { x: 16, y: 16 },
  })

  const buttonRect = pointer.element().getBoundingClientRect()
  const x = buttonRect.left + 16
  const y = buttonRect.top + 16
  const markerRect = marker.element().getBoundingClientRect()
  expect(markerRect.left).toBeLessThan(x)
  expect(markerRect.right).toBeGreaterThan(x)
  expect(markerRect.top).toBeLessThan(y)
  expect(markerRect.bottom).toBeGreaterThan(y)
  expect(pointer.element().contains(document.elementFromPoint(x, y))).toBe(true)

  await pointer.click()
  await expect.element(pointer).toHaveAttribute('aria-pressed', 'true')
  await expect.element(marker).not.toBeInTheDocument()
})

it('centers the toolbar above the inspector and adapts the inspector to its available width', async () => {
  const screen = await renderEditor()
  const pointer = screen.getByRole('button', { name: 'workflow.common.pointerMode' })
  await expect.element(pointer).toBeVisible()
  const initialTop = pointer.element().getBoundingClientRect().top

  await screen
    .getByRole('button', { name: 'workflowDebug.debug.variableInspect.trigger.cached' })
    .click()
  const variable = screen.getByRole('button', { name: /^LAYOUT_VARIABLE/ })
  const menu = screen.getByRole('button', { name: 'workflowDebug.debug.variableInspect.title' })
  await expect.element(variable).toBeVisible()
  await expect.element(menu).not.toBeInTheDocument()
  const openedTop = pointer.element().getBoundingClientRect().top
  expect(openedTop).toBeLessThan(initialTop)

  const resize = screen.getByRole('separator', {
    name: 'workflowDebug.debug.variableInspect.title',
  })
  resize.element().focus()
  await userEvent.keyboard('{Shift>}{ArrowUp}{/Shift}')
  await expect.poll(() => pointer.element().getBoundingClientRect().top).toBeLessThan(openedTop)

  await page.viewport(960, 760)
  await expect.element(menu).toBeVisible()
  const inspectorTop = resize.element().getBoundingClientRect().bottom
  await userEvent.pointer({ keys: '[MouseLeft]', coords: { x: 370, y: inspectorTop + 70 } })
  await expect.element(variable).not.toBeInTheDocument()
  await menu.click()
  await expect.element(variable).toBeVisible()
})

it('keeps reporting the side-panel width after leaving version restore', async () => {
  const { store } = await renderEditor()
  await expect.poll(() => store.getState().rightPanelWidth).toBe(540)

  store.getState().setIsRestoring(true)
  const pointer = page.getByRole('button', { name: 'workflow.common.pointerMode' })
  await expect.element(pointer).toBeDisabled()
  store.getState().setIsRestoring(false)
  await expect.element(pointer).toBeEnabled()

  await page.viewport(960, 760)
  await expect
    .poll(() => [store.getState().rightPanelWidth, store.getState().otherPanelWidth])
    .toEqual([520, 520])
})
