import type { Data } from '../graph-adapter'
import { NuqsTestingAdapter } from 'nuqs/adapters/testing'
import { useState } from 'react'
import { render } from 'vitest-browser-react'
import { createConsoleQueryWrapper } from '@/test/console/query-data'
import { QueryClientTestProvider } from '@/test/console/query-provider'
import { setupFakeApi } from '@/test/fake-api'
import { applyNodeEdit, projectToLogicView } from '../graph-adapter'
import { LogicCanvas } from '../logic-canvas'
import { NodeEditor } from '../node-editor'

setupFakeApi({
  console: {
    workspaces: {
      current: { models: { modelTypes: { byModelType: { get: () => ({ data: [] }) } } } },
    },
  },
})

const graph = (data: Data) => ({
  nodes: [{ id: 'n', type: 'custom', data: { title: 'First', ...data } }],
  edges: [],
})

function Editor({
  data,
  edited,
  disabled,
}: {
  data: Data
  edited: (value: Data) => void
  disabled: boolean
}) {
  const [draft, setDraft] = useState<Data>(() => graph(data))
  const node = projectToLogicView(draft).byId.get('n')
  if (!node) throw new Error('node must be visible')
  return (
    <NodeEditor
      node={node}
      disabled={disabled}
      edit={(patch) => {
        const next = applyNodeEdit(draft, 'n', patch)
        setDraft(next)
        edited(next)
      }}
    />
  )
}

async function setup(data: Data, disabled = false) {
  const edited = vi.fn()
  const { queryClient } = createConsoleQueryWrapper()
  const screen = await render(
    <NuqsTestingAdapter>
      <QueryClientTestProvider queryClient={queryClient}>
        <Editor data={data} edited={edited} disabled={disabled} />
      </QueryClientTestProvider>
    </NuqsTestingAdapter>,
  )
  return { screen, edited }
}

// spec: workspace-engine-selection/edit-a-prompt-and-reopen-in-classic
it('selects a node on the non-draggable canvas with a real pointer', async () => {
  const select = vi.fn()
  const view = projectToLogicView(graph({ type: 'llm', model: { name: 'Test model' } }))
  const screen = await render(
    <div style={{ width: 480, height: 300 }}>
      <LogicCanvas view={view} steps={[]} onSelect={select} />
    </div>,
  )
  const node = screen.getByRole('button', { name: 'First', exact: true })
  await expect.element(node).toHaveAccessibleDescription(/Test model/i)
  const summary = screen.getByText('Test model').element().getBoundingClientRect()
  const hit = document.elementFromPoint(
    summary.x + summary.width / 2,
    summary.y + summary.height / 2,
  )
  expect(hit?.closest('button')).toBe(node.element())
  await node.click()
  expect(select).toHaveBeenCalledWith('n')
})

it('changes the second message only, preserving prompt identities and model settings', async () => {
  const data = {
    type: 'llm',
    model: { mode: 'chat', custom: true },
    prompt_template: [
      { id: 'a', role: 'system', text: 'Keep' },
      { id: 'b', role: 'user', text: 'Hello', custom: 4 },
    ],
  }
  const { screen, edited } = await setup(data)
  await screen.getByRole('textbox', { name: /prompt.*user/i }).fill('Bye')
  expect(edited).toHaveBeenLastCalledWith(
    graph({
      ...data,
      prompt_template: [data.prompt_template[0], { ...data.prompt_template[1], text: 'Bye' }],
    }),
  )
})

it('edits input requirements without renaming selector references', async () => {
  const variable = { variable: 'query', type: 'text-input', label: 'Query', required: false }
  const { screen, edited } = await setup({ type: 'start', variables: [variable] })
  await screen.getByRole('switch', { name: /query/i }).click()
  expect(edited).toHaveBeenLastCalledWith(
    graph({ type: 'start', variables: [{ ...variable, required: true }] }),
  )
})

it.each([
  { type: 'answer', field: /blocks.answer/, before: { answer: 'one' }, after: { answer: 'two' } },
  {
    type: 'end',
    field: /common.output/,
    before: { outputs: [{ variable: 'one', value_selector: ['n1', 'text'] }] },
    after: { outputs: [{ variable: 'two', value_selector: ['n1', 'text'] }] },
  },
  {
    type: 'tool',
    field: /question/,
    before: { tool_parameters: { question: { type: 'mixed', value: 'one' } } },
    after: { tool_parameters: { question: { type: 'mixed', value: 'two' } } },
  },
  {
    type: 'if-else',
    field: /modal.value/,
    before: {
      cases: [{ case_id: 'b', conditions: [{ id: 'c', comparison_operator: 'is', value: 'one' }] }],
    },
    after: {
      cases: [{ case_id: 'b', conditions: [{ id: 'c', comparison_operator: 'is', value: 'two' }] }],
    },
  },
])('preserves unrelated $type settings', async ({ type, field, before, after }) => {
  const extra = { type, untouched: true }
  const { screen, edited } = await setup({ ...extra, ...before })
  await screen.getByRole('textbox', { name: field }).fill('two')
  expect(edited).toHaveBeenLastCalledWith(graph({ ...extra, ...after }))
})

it('updates retrieval depth without dropping reranking options', async () => {
  const data = {
    type: 'knowledge-retrieval',
    multiple_retrieval_config: { top_k: 3, reranking_enable: true },
  }
  const { screen, edited } = await setup(data)
  await screen.getByRole('spinbutton').fill('6')
  expect(edited).toHaveBeenLastCalledWith(
    graph({ ...data, multiple_retrieval_config: { top_k: 6, reranking_enable: true } }),
  )
})

// spec: workspace-engine-selection/inspect-a-run-with-unsupported-editors
it('shows only structure for an unsupported node, with no editable fields or credential values', async () => {
  const { screen } = await setup({ type: 'custom-tool', inputs: { secret: 'do-not-show' } })
  await expect.element(screen.getByText(/studioV2\.classic/)).toBeVisible()
  await expect.element(screen.getByText('inputs')).toBeVisible()
  await expect.element(screen.getByText(/do-not-show/)).not.toBeInTheDocument()
  await expect.element(screen.getByRole('textbox')).not.toBeInTheDocument()
})

it('locks editing for a viewer', async () => {
  const { screen } = await setup({ type: 'answer', answer: 'Read only' }, true)
  await expect.element(screen.getByRole('textbox', { name: /blocks.answer/ })).toBeDisabled()
})
