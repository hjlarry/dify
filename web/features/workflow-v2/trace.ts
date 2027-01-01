import type { StreamCallbacks } from '@/service/event-stream'
import type { NodeTracing } from '@/types/workflow'
import { noop } from '@tanstack/react-query'
import { asText, record } from './graph-adapter'

export type Step = {
  id: string
  nodeId: string
  title: string
  status: string
  predecessor?: string
  inputs?: unknown
  outputs?: unknown
  elapsed?: number
  tokens?: number
  error?: string
}

export type Trace = {
  status: string
  steps: Step[]
  taskId?: string
  runId?: string
  error?: string
  elapsed?: number
  tokens?: number
  outputs?: unknown
  text: string
}

export const initialTrace = (): Trace => ({ status: 'running', steps: [], text: '' })

// A loop can visit the same node several times. Match start and finish
// by execution, preserving the order in which concurrent steps began.
export function updateStep(steps: Step[], data: Partial<NodeTracing>, status: string) {
  if (!data.node_id) return steps
  const id = data.node_execution_id || data.id || `${data.node_id}-${data.index}`
  const index = steps.findIndex((step) => step.id === id)
  const previous = steps[index]
  const usage = record(record(data.outputs).usage)
  const measured = data.execution_metadata?.total_tokens ?? usage.total_tokens
  const step: Step = {
    id,
    nodeId: data.node_id,
    title: data.title || previous?.title || data.node_id,
    status,
    predecessor: data.predecessor_node_id || previous?.predecessor,
    inputs: data.inputs ?? previous?.inputs,
    outputs: data.outputs ?? previous?.outputs,
    elapsed: data.elapsed_time,
    tokens: typeof measured === 'number' ? measured : undefined,
    error: data.error,
  }
  if (!previous) return [...steps, step]
  const updated = [...steps]
  updated[index] = step
  return updated
}

export type Update = (trace: Trace) => Trace

export function traceCallbacks(dispatch: (update: Update) => void): StreamCallbacks {
  const step = (data: NodeTracing, status: string) =>
    dispatch((trace) => ({ ...trace, steps: updateStep(trace.steps, data, status) }))
  const start = ({ data }: { data: NodeTracing }) => step(data, 'running')
  const finish = ({ data }: { data: NodeTracing }) =>
    step(data, data.status || (data.error ? 'failed' : 'succeeded'))
  const append = (text: string) => dispatch((trace) => ({ ...trace, text: trace.text + text }))
  return {
    onWorkflowStarted: (event) =>
      dispatch((trace) => ({
        ...trace,
        taskId: event.task_id,
        runId: event.workflow_run_id,
      })),
    onNodeStarted: start,
    onNodeFinished: finish,
    onNodeRetry: ({ data }) => step(data, 'retry'),
    onIterationStart: start,
    onIterationFinish: finish,
    onLoopStart: start,
    onLoopFinish: finish,
    onTextChunk: ({ data }) => append(data.text),
    onTextReplace: ({ data }) => dispatch((trace) => ({ ...trace, text: data.text })),
    onData: append,
    onWorkflowPaused: ({ data }) =>
      dispatch((trace) => ({ ...trace, status: 'paused', outputs: data.outputs })),
    onWorkflowFinished: ({ data }) =>
      dispatch((trace) => ({
        ...trace,
        status: data.status,
        outputs: data.outputs,
        error: data.error,
        elapsed: data.elapsed_time,
        tokens: data.total_tokens,
      })),
    onNotifyError: noop,
    onError: (message) => dispatch((trace) => ({ ...trace, status: 'failed', error: message })),
    onCompleted: (_, message) => {
      dispatch((trace) =>
        trace.status === 'running'
          ? {
              ...trace,
              status: 'interrupted',
              error: asText(message),
            }
          : trace,
      )
    },
  }
}
