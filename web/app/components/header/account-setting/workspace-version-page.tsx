import type { WorkspaceEngineChoice } from '@dify/contracts/api/console/workspaces/types.gen'
import { Button } from '@langgenius/dify-ui/button'
import { Switch } from '@langgenius/dify-ui/switch'
import { useMutation, useQuery } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { LoadingPlaceholder } from '@/app/components/base/loading-placeholder'
import { consoleQuery } from '@/service/console'

export default function WorkspaceVersionPage({ workspaceId }: { workspaceId: string }) {
  const { t } = useTranslation(['accountSettings', 'common'])
  const descriptionId = useId()
  const [choice, setChoice] = useState<WorkspaceEngineChoice['engine']>()
  const preference = consoleQuery.workspaces.current.enginePreference
  const query = useQuery(preference.get.queryOptions({ staleTime: 0 }))
  const update = useMutation(
    preference.put.mutationOptions({
      // Remount every workspace-scoped consumer, including the active editor.
      onSuccess: () => globalThis.location.reload(),
    }),
  )

  if (query.isPending) return <LoadingPlaceholder />
  if (query.isError || query.data.workspace_id !== workspaceId) {
    return (
      <Button onClick={() => globalThis.location.reload()}>
        {t(($) => $['errorBoundary.reloadPage'], { ns: 'common' })}
      </Button>
    )
  }
  const { engine, source, pending_approvals } = query.data
  const locked = source === 'override'
  const selected = locked ? engine : (choice ?? engine)
  const label = t(($) => $['workspaceVersion.useNew'])
  return (
    <div className="grid max-w-xl gap-4 pt-1">
      <div className="flex items-start gap-5">
        <div className="grid grow gap-1">
          <span className="system-md-semibold text-text-primary">{label}</span>
          <p id={descriptionId} className="system-sm-regular text-text-tertiary">
            {t(($) => $['workspaceVersion.description'])}
          </p>
        </div>
        <Switch
          aria-label={label}
          aria-describedby={descriptionId}
          checked={selected === 'go'}
          disabled={locked || update.isPending}
          onCheckedChange={(checked) => {
            setChoice(checked ? 'go' : 'python')
            // Check for new approvals before offering to save.
            void query.refetch()
          }}
        />
      </div>
      {locked && (
        <p className="system-sm-regular text-text-secondary">
          {t(($) => $['workspaceVersion.override'])}
        </p>
      )}
      {pending_approvals > 0 && (
        <p
          role="status"
          className="rounded-lg bg-state-warning-hover p-3 system-sm-regular text-text-secondary"
        >
          {t(($) => $['workspaceVersion.pending'], { total: pending_approvals })}
        </p>
      )}
      {selected !== engine && (
        <div className="flex justify-end gap-2">
          <Button disabled={update.isPending} onClick={() => setChoice(undefined)}>
            {t(($) => $['operation.cancel'], { ns: 'common' })}
          </Button>
          <Button
            variant="primary"
            disabled={query.isFetching || update.isPending}
            loading={update.isPending}
            onClick={() => update.mutate({ body: { workspace_id: workspaceId, engine: selected } })}
          >
            {t(($) => $['workspaceVersion.save'])}
          </Button>
        </div>
      )}
    </div>
  )
}
