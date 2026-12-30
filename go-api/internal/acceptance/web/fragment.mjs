// Run from web/ with Node's module loader on stdin. Add one assertion to
// the existing unit suite in memory so it uses Studio's real editor catalog.
import { startVitest } from 'vitest/node'

const suffix = '/point-and-talk/__tests__/fragment.spec.ts'
const roundTrip = `
import { readFileSync, writeFileSync } from 'node:fs'
it('applies streamed Go canvas changes to a fresh Studio graph', () => {
  const dir = process.env.CANVAS_DIRECTORY
  const base = { nodes: [createStartNode({ id: 'start', position: { x: 0, y: 0 }, data: { title: 'Start', variables: [] } })], edges: [] }
  const origin = { x: 340, y: 0 }
  const request = {
    instruction: '增加模型和输出节点',
    available_types: ['start', 'llm', 'end'],
    ...snapshotCanvas(base, origin),
    draft: privateDraft(base, editor.defaults),
  }
  const { input, changes } = JSON.parse(readFileSync(dir + '/changes.json', 'utf8'))
  expect(JSON.parse(JSON.stringify(request))).toEqual(input)
  let graph = base
  for (const change of changes)
    graph = renderChanges(graph, graph, change, origin, editor.defaults)
  expect(graph.nodes.map(n => n.data.type).sort()).toEqual(['end', 'llm', 'start'])
  expect(graph.edges.length).toBe(2)
  writeFileSync(dir + '/graph.json', JSON.stringify(graph))
})
`

const test = await startVitest('test', ['app/components/workflow' + suffix], {
  run: true,
  watch: false,
  project: ['unit'],
  passWithNoTests: false,
}, {
  plugins: [{
    name: 'studio-canvas-round-trip',
    enforce: 'pre',
    transform(source, id) {
      if (id.endsWith(suffix))
        return source + '\n' + roundTrip
    },
  }],
})
await test.close()
