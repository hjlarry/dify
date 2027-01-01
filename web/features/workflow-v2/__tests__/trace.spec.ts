import { streamEvents } from '@/service/event-stream'
import { initialTrace, traceCallbacks } from '../trace'

async function replay(frames: unknown[]) {
  let trace = initialTrace()
  const seen = [trace]
  const callbacks = traceCallbacks((update) => {
    trace = update(trace)
    seen.push(trace)
  })
  const events = async function* () {
    for (const event of frames) yield event
  }
  await new Promise<void>((resolve) => {
    streamEvents(() => Promise.resolve(events()), {
      ...callbacks,
      onCompleted: (failed, message) => {
        void callbacks.onCompleted?.(failed, message)
        resolve()
      },
    })
  })
  return { trace, seen }
}

// spec: workspace-engine-selection/inspect-a-run-with-unsupported-editors
describe('draft runtime events', () => {
  it('keeps every execution and its predecessor when parallel branches finish out of order', async () => {
    const first = { node_id: 'llm', id: 'a' }
    const second = { node_id: 'llm', id: 'b' }
    const { trace, seen } = await replay([
      { event: 'workflow_started', task_id: 'task', workflow_run_id: 'run', data: {} },
      {
        event: 'node_started',
        data: { ...first, predecessor_node_id: 'loop', inputs: { prompt: 'one' } },
      },
      { event: 'node_started', data: { ...second, inputs: { prompt: 'two' } } },
      { event: 'text_chunk', data: { text: 'hello' } },
      {
        event: 'node_finished',
        data: {
          ...second,
          elapsed_time: 0.42,
          execution_metadata: { total_tokens: 23 },
          status: 'succeeded',
          outputs: { text: 'two' },
        },
      },
      {
        event: 'node_finished',
        data: {
          ...first,
          status: 'succeeded',
          outputs: { text: 'one', usage: { total_tokens: 11 } },
        },
      },
      {
        event: 'workflow_finished',
        data: {
          status: 'succeeded',
          total_tokens: 34,
          elapsed_time: 0.5,
          outputs: { result: 'hello' },
        },
      },
    ])
    expect(
      seen.some((t) => t.steps.length === 2 && t.steps.every((s) => s.status === 'running')),
    ).toBe(true)
    expect(trace).toMatchObject({
      status: 'succeeded',
      taskId: 'task',
      runId: 'run',
      text: 'hello',
      tokens: 34,
      elapsed: 0.5,
      outputs: { result: 'hello' },
      steps: [
        {
          id: 'a',
          tokens: 11,
          predecessor: 'loop',
          inputs: { prompt: 'one' },
          outputs: { text: 'one' },
        },
        { id: 'b', tokens: 23, elapsed: 0.42, inputs: { prompt: 'two' }, outputs: { text: 'two' } },
      ],
    })
  })

  it('preserves pauses and errors and never reports success on a truncated stream', async () => {
    const started = { event: 'node_started', data: { node_id: 'tool', id: '1' } }
    const incomplete = await replay([started])
    expect(incomplete.trace.status).toBe('interrupted')
    const paused = await replay([
      started,
      { event: 'workflow_paused', data: { outputs: { review: true } } },
    ])
    expect(paused.trace).toMatchObject({ status: 'paused', outputs: { review: true } })
    const failed = await replay([
      started,
      { event: 'node_finished', data: { ...started.data, status: 'failed', error: 'timeout' } },
      { event: 'workflow_finished', data: { status: 'failed', error: 'tool failed' } },
    ])
    expect(failed.trace).toMatchObject({
      status: 'failed',
      error: 'tool failed',
      steps: [{ error: 'timeout' }],
    })
  })
})
