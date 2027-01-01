import type { Draft } from './draft'
import type { Data } from './graph-adapter'
import { isDefinedError, ORPCError } from '@orpc/client'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { consoleQuery } from '@/service/console'
import { useRequestErrorMessage } from '@/service/use-request-error-message'
import { readDraft } from './draft'
import { applyNodeEdit } from './graph-adapter'

const emptyDraft: Draft = { graph: {}, features: {}, conversation_variables: [] }

export function useDraft(appId: string) {
  const params = { app_id: appId }
  const api = consoleQuery.apps.byAppId.workflows.draft
  const query = useQuery(
    api.get.queryOptions({
      input: { params },
      retry: false,
      staleTime: 0,
      refetchOnWindowFocus: false,
      meta: { errorToast: false },
      select: readDraft,
    }),
  )
  const mutation = useMutation(api.post.mutationOptions({ meta: { errorToast: false } }))
  // Keep the original hash with the first local edit, even if a query refreshes
  // in the background. The server can then detect a competing save.
  const [pending, setPending] = useState<Draft>()
  const missing =
    query.error instanceof ORPCError &&
    isDefinedError(query.error) &&
    query.error.code === 'draft_workflow_not_exist'
  const conflict =
    mutation.error instanceof ORPCError &&
    isDefinedError(mutation.error) &&
    mutation.error.code === 'draft_workflow_not_sync'
  const source = missing ? emptyDraft : query.data
  const draft = pending ?? source
  const loadError = useRequestErrorMessage(missing ? null : query.error)
  const saveError = useRequestErrorMessage(mutation.error)

  function edit(nodeId: string, patch: Data) {
    setPending((old) => {
      const current = old ?? source
      if (!current) return old
      const graph = applyNodeEdit(current.graph, nodeId, patch)
      return current.graph === graph ? old : { ...current, graph }
    })
  }

  function save() {
    if (!pending || mutation.isPending || conflict) return
    mutation.mutate({ params, body: pending }, { onSuccess: () => setPending(undefined) })
  }

  async function reload() {
    const fresh = await query.refetch()
    if (fresh.isError) return
    mutation.reset()
    setPending(undefined)
  }

  return {
    draft,
    loadError,
    saveError,
    conflict,
    edit,
    save,
    reload,
    dirty: !!pending,
    saving: mutation.isPending,
    loading: query.isFetching,
    create: setPending,
    discard: () => {
      mutation.reset()
      setPending(undefined)
    },
  }
}
