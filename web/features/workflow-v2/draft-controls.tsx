import type { useDraft } from './use-draft'
import {
  AlertDialog,
  AlertDialogCancelButton,
  AlertDialogConfirmButton,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from '@langgenius/dify-ui/alert-dialog'
import { Button } from '@langgenius/dify-ui/button'
import { useMutation } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useBeforeUnload, useBlocker } from 'react-router'
import { toast } from '@/app/notifications'
import { consoleQuery } from '@/service/console'

export function DiscardChanges({ state }: { state: ReturnType<typeof useDraft> }) {
  const { t } = useTranslation(['workflow', 'permission', 'common'])
  const [open, setOpen] = useState(false)
  const blocker = useBlocker(
    ({ currentLocation, nextLocation }) => currentLocation.pathname !== nextLocation.pathname,
  )
  useBeforeUnload((event) => {
    event.preventDefault()
  })
  const leaving = blocker.state === 'blocked'
  const reload = state.conflict && !leaving
  return (
    <AlertDialog
      open={open || leaving}
      onOpenChange={(next) => {
        if (!next && leaving) blocker.reset()
        setOpen(next)
      }}
    >
      <AlertDialogTrigger render={<Button size="sm" variant="ghost" disabled={state.saving} />}>
        {state.conflict
          ? t(($) => $['draftConflict.resolve'])
          : t(($) => $['operation.reset'], { ns: 'common' })}
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>
            {reload
              ? t(($) => $['draftConflict.title'])
              : t(($) => $['discard.title'], { ns: 'permission' })}
          </AlertDialogTitle>
          <AlertDialogDescription>
            {reload
              ? t(($) => $['draftConflict.description'])
              : t(($) => $['discard.description'], { ns: 'permission' })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancelButton>
            {t(($) => $['discard.keepEditing'], { ns: 'permission' })}
          </AlertDialogCancelButton>
          <AlertDialogConfirmButton
            disabled={state.saving}
            onClick={() => {
              if (leaving) blocker.proceed()
              else if (reload) void state.reload()
              else state.discard()
            }}
          >
            {reload
              ? t(($) => $['draftConflict.confirmReload'])
              : t(($) => $['discard.confirm'], { ns: 'permission' })}
          </AlertDialogConfirmButton>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}

export function Publish({
  appId,
  name,
  disabled,
}: {
  appId: string
  name: string
  disabled: boolean
}) {
  const { t } = useTranslation(['workflow', 'common'])
  const publish = useMutation(consoleQuery.apps.byAppId.workflows.publish.post.mutationOptions())
  const label = t(($) => $['common.publish'])
  return (
    <AlertDialog>
      <AlertDialogTrigger
        render={<Button size="sm" disabled={disabled} loading={publish.isPending} />}
      >
        {label}
      </AlertDialogTrigger>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{label}</AlertDialogTitle>
          <AlertDialogDescription>
            {t(($) => $['studioV2.publishNotice'], { name })}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancelButton>
            {t(($) => $['operation.cancel'], { ns: 'common' })}
          </AlertDialogCancelButton>
          <AlertDialogConfirmButton
            disabled={disabled || publish.isPending}
            onClick={() => {
              publish.mutate(
                { params: { app_id: appId }, body: {} },
                {
                  onSuccess: (result) => {
                    if (result.warning) toast.warning(result.warning)
                    else toast.success(t(($) => $['common.published']))
                  },
                },
              )
            }}
          >
            {label}
          </AlertDialogConfirmButton>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
