import type { Data } from './graph-adapter'
import type { Trace } from './trace'
import type { StreamRequest } from '@/service/event-stream'
import { useMutation } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { consoleClient, consoleQuery } from '@/service/console'
import { streamEvents } from '@/service/event-stream'
import { initialTrace, traceCallbacks } from './trace'

export function useTrace(appId: string, chat: boolean) {
  const [trace, setTrace] = useState<Trace | null>(null)
  const activeRef = useRef<AbortController | null>(null)
  useEffect(() => () => activeRef.current?.abort(), [])
  const stop = useMutation(
    consoleQuery.apps.byAppId.workflowRuns.tasks.byTaskId.stop.post.mutationOptions(),
  )
  function run(inputs: Data, query: string) {
    activeRef.current?.abort()
    const owner = new AbortController()
    activeRef.current = owner
    stop.reset()
    setTrace(initialTrace())
    const params = { app_id: appId }
    const request: StreamRequest = chat
      ? (options) =>
          consoleClient.apps.byAppId.advancedChat.workflows.draft.run.post(
            {
              params,
              body: { inputs, query },
            },
            options,
          )
      : (options) =>
          consoleClient.apps.byAppId.workflows.draft.run.post({ params, body: { inputs } }, options)
    streamEvents(request, {
      ownerSignal: owner.signal,
      ...traceCallbacks((update) => setTrace((current) => current && update(current))),
    })
  }
  function requestStop() {
    // The stop endpoint acknowledges the command. The stream decides the final status.
    if (trace?.taskId && trace.status === 'running')
      stop.mutate({ params: { app_id: appId, task_id: trace.taskId } })
  }
  return {
    trace,
    clear: () => setTrace(null),
    run,
    requestStop,
    stopping: stop.isPending || stop.isSuccess,
    stopError: stop.error,
  }
}
