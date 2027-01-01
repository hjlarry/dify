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
import { useTranslation } from 'react-i18next'
import { useBeforeUnload } from 'react-router'
import { useWorkflowRefreshDraft } from '../hooks/use-workflow-refresh-draft'

export function DraftConflict() {
  const { t } = useTranslation(['workflow'])
  const { handleRefreshWorkflowDraft } = useWorkflowRefreshDraft()
  useBeforeUnload((event) => event.preventDefault())

  return (
    <div className="flex items-center gap-1 text-text-warning">
      <span role="alert" className="system-xs-medium">
        {t(($) => $['draftConflict.unsaved'])}
      </span>
      <AlertDialog>
        <AlertDialogTrigger render={<Button size="sm" variant="ghost" />}>
          {t(($) => $['draftConflict.resolve'])}
        </AlertDialogTrigger>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $['draftConflict.title'])}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $['draftConflict.description'])}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancelButton>{t(($) => $['draftConflict.cancel'])}</AlertDialogCancelButton>
            <AlertDialogConfirmButton onClick={() => handleRefreshWorkflowDraft()}>
              {t(($) => $['draftConflict.confirmReload'])}
            </AlertDialogConfirmButton>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
