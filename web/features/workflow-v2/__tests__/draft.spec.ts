import { readDraft, starterGraph } from '../draft'
import { projectToLogicView } from '../graph-adapter'

// spec: workspace-engine-selection/edit-a-prompt-and-reopen-in-classic
describe('portable draft writes', () => {
  it('sends the optimistic hash and conversation variables without replaying masked secrets', () => {
    const draft = {
      graph: { nodes: [], comments: ['review'] },
      features: { opening_statement: 'Hi' },
      conversation_variables: [],
      hash: 'expected',
    }
    expect(
      readDraft({
        ...draft,
        id: 'id',
        version: 'draft',
        tool_published: false,
        updated_at: 1,
        created_at: 1,
        environment_variables: [],
        marked_comment: '',
        marked_name: '',
        rag_pipeline_variables: [],
      }),
    ).toEqual(draft)
  })

  it.each([true, false])(
    'links the starter to the correct input and output for chat=%s',
    (chat) => {
      const note = { id: 'note', type: 'custom-note', data: { text: 'keep this' } }
      const graph = starterGraph(
        { nodes: [note], viewport: { zoom: 1 } },
        {
          chat,
          model: { model: 'test', provider: { provider: 'provider' } },
          titles: ['Input', 'Model', 'Response'],
        },
      )
      expect(graph).toMatchObject({ viewport: { zoom: 1 } })
      expect(graph.nodes[0]).toBe(note)
      const view = projectToLogicView(graph)
      const [first, llm, last] = view.roots
      if (!first || !llm || !last) throw new Error('incomplete starter')
      expect(view.roots.map((n) => n.kind)).toEqual(['start', 'llm', chat ? 'answer' : 'end'])
      expect(view.edges.map((e) => [e.source, e.target])).toEqual([
        [first.id, llm.id],
        [llm.id, last.id],
      ])
      expect(llm._raw.data).toMatchObject({
        model: { name: 'test', provider: 'provider' },
        prompt_template: [{ text: chat ? '{{#sys.query#}}' : `{{#${first.id}.query#}}` }],
      })
      expect(last._raw.data).toMatchObject(
        chat
          ? { answer: `{{#${llm.id}.text#}}` }
          : { outputs: [{ value_selector: [llm.id, 'text'] }] },
      )
    },
  )
})
