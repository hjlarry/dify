import type { Draft } from './draft'
import { Button } from '@langgenius/dify-ui/button'
import { cn } from '@langgenius/dify-ui/cn'
import { IconButton } from '@langgenius/dify-ui/icon-button'
import { useQuery, useSuspenseQuery } from '@tanstack/react-query'
import { useAtomValue } from 'jotai'
import { useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { LoadingPlaceholder } from '@/app/components/base/loading-placeholder'
import { appPermissionContext } from '@/context/permission-state'
import { consoleQuery } from '@/service/console'
import { getAppACLCapabilities } from '@/utils/permission'
import { starterGraph } from './draft'
import { DiscardChanges, Publish } from './draft-controls'
import { isRecord, items, projectToLogicView } from './graph-adapter'
import { LogicCanvas, NodeIcon } from './logic-canvas'
import { NodeEditor } from './node-editor'
import { RunPanel } from './run-panel'
import { useDraft } from './use-draft'
import { useTrace } from './use-trace'

function Starter({
  chat,
  draft,
  create,
}: {
  chat: boolean
  draft: Draft
  create: (draft: Draft) => void
}) {
  const { t } = useTranslation(['workflow', 'common'])
  const model = useQuery(
    consoleQuery.workspaces.current.defaultModel.get.queryOptions({
      input: { query: { model_type: 'llm' } },
    }),
  )
  return (
    <div className="flex h-full flex-col items-center justify-center gap-4 p-6">
      <span aria-hidden className="i-ri-node-tree size-8 text-text-accent" />
      <p className="max-w-xs text-center system-sm-regular text-text-secondary">
        {t(($) => $['studioV2.starter'])}
      </p>
      <Button
        variant="primary"
        loading={model.isPending}
        onClick={() =>
          create({
            ...draft,
            graph: starterGraph(draft.graph, {
              chat,
              model: model.data?.data,
              titles: [
                t(($) => $['blocks.start']),
                t(($) => $['blocks.llm']),
                chat ? t(($) => $['blocks.answer']) : t(($) => $['blocks.end']),
              ],
            }),
          })
        }
      >
        {t(($) => $['operation.create'], { ns: 'common' })}
      </Button>
    </div>
  )
}

export default function LogicStudio({ appId }: { appId: string }) {
  const { t } = useTranslation(['workflow', 'common'])
  const { data: app } = useSuspenseQuery(
    consoleQuery.apps.byAppId.get.queryOptions({ input: { params: { app_id: appId } } }),
  )
  const permissions = useAtomValue(appPermissionContext(app.mode))
  const { canEdit, canTestAndRun, canReleaseAndVersion } = getAppACLCapabilities(app, permissions)
  const chat = app.mode === 'advanced-chat'
  const state = useDraft(appId)
  const { draft } = state
  const view = useMemo(() => projectToLogicView(draft?.graph ?? {}), [draft?.graph])
  const tests = useTrace(appId, chat)
  const running = tests.trace?.status === 'running'
  const [panel, setPanel] = useState<'edit' | 'run'>()
  const [selected, setSelected] = useState<string>()
  const node = selected ? view.byId.get(selected) : undefined
  const formId = useId()
  const start = view.roots.find((n) => n.kind === 'start')
  const variables = items(start?._raw.data.variables).filter(isRecord)
  const ready = !state.dirty && !state.loadError && !!draft?.hash && view.byId.size > 0
  const showRun = panel === 'run' && canTestAndRun && ready
  const showEditor = panel === 'edit' && !!node
  const panelOpen = showRun || showEditor
  const error =
    state.loadError ?? (state.conflict ? t(($) => $['studioV2.conflict']) : state.saveError)
  const runLabel = t(($) => $['common.run'])
  if (!draft && !error) return <LoadingPlaceholder />

  return (
    <div className="flex size-full min-w-0 flex-col bg-background-default-subtle">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-divider-subtle bg-components-panel-bg px-4 py-2">
        <h1 className="flex items-center gap-1.5 system-sm-semibold text-text-primary">
          <span aria-hidden className="i-ri-node-tree size-4 text-text-accent" />
          {t(($) => $['studioV2.logicView'])}
        </h1>
        {!canEdit && (
          <span className="system-xs-medium text-text-tertiary">
            {t(($) => $['common.viewOnly'])}
          </span>
        )}
        {state.dirty && (
          <span role="status" className="system-xs-medium text-text-warning-secondary">
            {t(($) => $['studioV2.unsaved'])}
          </span>
        )}
        <div className="ms-auto flex flex-wrap items-center gap-1.5">
          {state.dirty && <DiscardChanges state={state} />}
          {canEdit && (
            <Button
              type="submit"
              form={formId}
              size="sm"
              loading={state.saving}
              disabled={!state.dirty || state.conflict || running}
            >
              {t(($) => $['operation.save'], { ns: 'common' })}
            </Button>
          )}
          {canTestAndRun && (
            <Button
              size="sm"
              variant="primary"
              disabled={!ready}
              aria-expanded={showRun}
              onClick={() => setPanel(showRun ? undefined : 'run')}
            >
              <span aria-hidden className="i-ri-play-line size-4" />
              {running ? t(($) => $['common.running']) : runLabel}
            </Button>
          )}
          {canReleaseAndVersion && (
            <Publish appId={appId} name={app.name} disabled={!ready || running} />
          )}
        </div>
      </div>
      {error && (
        <div
          role="alert"
          className="flex items-center gap-2 bg-state-destructive-hover px-4 py-2 system-sm-regular text-text-destructive"
        >
          <span className="grow wrap-anywhere">{error}</span>
          {state.loadError && !state.dirty && (
            <Button size="sm" loading={state.loading} onClick={() => void state.reload()}>
              {t(($) => $['operation.retry'], { ns: 'common' })}
            </Button>
          )}
        </div>
      )}
      <div className="relative flex min-h-0 grow">
        <div className="min-w-0 grow">
          {view.byId.size > 0 ? (
            <LogicCanvas
              key={draft?.hash ?? 'local'}
              view={view}
              selectedId={selected}
              steps={tests.trace?.steps ?? []}
              onSelect={(id) => {
                setSelected(id)
                setPanel('edit')
              }}
            />
          ) : draft && canEdit ? (
            <Starter draft={draft} chat={chat} create={state.create} />
          ) : null}
        </div>
        <aside
          hidden={!panelOpen}
          aria-label={showRun ? runLabel : node?.title}
          className={cn(
            'absolute inset-y-0 end-0 z-10 w-96 max-w-full shrink-0 flex-col border-s border-divider-regular bg-components-panel-bg shadow-sm lg:static',
            panelOpen && 'flex',
          )}
        >
          <div className="flex shrink-0 items-center gap-2 border-b border-divider-subtle px-4 py-3">
            {showEditor && <NodeIcon kind={node.kind} />}
            <h2 className="min-w-0 grow truncate system-md-semibold text-text-primary">
              {showRun ? runLabel : node?.title}
            </h2>
            <IconButton
              aria-label={t(($) => $['operation.close'], { ns: 'common' })}
              onClick={() => setPanel(undefined)}
            >
              <span aria-hidden className="i-ri-close-line size-4" />
            </IconButton>
          </div>
          <div className="min-h-0 grow overflow-y-auto p-4">
            <form
              id={formId}
              onSubmit={(event) => {
                event.preventDefault()
                if (canEdit && !running) state.save()
              }}
            >
              {showEditor && (
                <NodeEditor
                  key={node.id}
                  node={node}
                  disabled={!canEdit || state.saving || running}
                  edit={(patch) => {
                    if (canEdit && !state.saving && !running) {
                      tests.clear()
                      state.edit(node.id, patch)
                    }
                  }}
                />
              )}
            </form>
            {showRun && (
              <RunPanel chat={chat} state={tests} variables={variables} focus={setSelected} />
            )}
          </div>
        </aside>
      </div>
    </div>
  )
}
