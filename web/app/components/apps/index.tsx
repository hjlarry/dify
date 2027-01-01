import type { RecommendedAppResponse } from '@dify/contracts/api/console/explore/types.gen'
import type { TemplateCreatePayload } from '@/features/app-creation/template-create-dialog'
import { createDialogHandle } from '@langgenius/dify-ui/dialog'
import { noop, useQuery, useQueryClient } from '@tanstack/react-query'
import { useAtomValue } from 'jotai'
import { parseAsString, useQueryState } from 'nuqs'
import { lazy, Suspense, useState } from 'react'
import TryApp from '@/app/components/explore/try-app'
import { EducationExpireNotice } from '@/app/routes/standalone/education/expire-notice'
import { workspacePermissionKeysAtom } from '@/context/permission-state'
import DSLConfirmModal from '@/features/app-creation/dsl-version-confirm-dialog'
import { TemplateCreateDialog } from '@/features/app-creation/template-create-dialog'
import { useAppImport } from '@/features/app-creation/use-app-import'
import { DSLImportMode } from '@/models/app'
import { consoleQuery } from '@/service/console'
import { workspaceFeatureOptions } from '@/service/workspace-features'
import { trackCreateApp } from '@/utils/create-app-tracking'
import { hasPermission } from '@/utils/permission'
import { List } from './list'

const ImportFromMarketplaceTemplateModal = lazy(
  () => import('./import-from-marketplace-template-modal'),
)

const AppsContent = () => {
  const queryClient = useQueryClient()
  const workspacePermissionKeys = useAtomValue(workspacePermissionKeysAtom)
  const canCreateApp = hasPermission(workspacePermissionKeys, 'app.create_and_management')
  const [templateId, setTemplateId] = useQueryState('template-id', parseAsString)

  const [createHandle] = useState(() => createDialogHandle<TemplateCreatePayload>())
  const [previewHandle] = useState(() => createDialogHandle<RecommendedAppResponse>())
  const { data: trialEnabled } = useQuery(workspaceFeatureOptions('enable_installed_apps'))
  const { data: allowCompletion } = useQuery(workspaceFeatureOptions('enable_completion_create'))
  const createLearnDify = (app: RecommendedAppResponse) => {
    if (canCreateApp && (allowCompletion || app.app?.mode !== 'completion'))
      createHandle.openWithPayload({ app })
  }
  const openPreview = (app: RecommendedAppResponse) => {
    if (!trialEnabled) return createLearnDify(app)
    // Start the workflow request while the preview dialog's code and app details load.
    if (app.app?.mode === 'workflow' || app.app?.mode === 'advanced-chat') {
      void queryClient
        .query(
          consoleQuery.trialApps.byAppId.workflows.get.queryOptions({
            input: { params: { app_id: app.app_id } },
          }),
        )
        .catch(noop)
    }
    previewHandle.openWithPayload(app)
  }

  const isTemplateModalOpen = Boolean(canCreateApp && templateId)
  const [retainedTemplateId, setRetainedTemplateId] = useState<string | null>(() =>
    isTemplateModalOpen ? templateId : null,
  )
  if (isTemplateModalOpen && templateId && templateId !== retainedTemplateId)
    setRetainedTemplateId(templateId)

  const handleCloseTemplateModal = () => {
    void setTemplateId(null)
  }

  const appImport = useAppImport({ listMode: 'all' })

  const handleMarketplaceTemplateConfirm = async (dslContent: string) => {
    if (!canCreateApp) return

    await appImport.startImport(
      {
        mode: DSLImportMode.YAML_CONTENT,
        yaml_content: dslContent,
      },
      {
        onCompleted: (response) => {
          if (response.app_mode)
            trackCreateApp({
              source: 'external',
              templateId: templateId || undefined,
              appMode: response.app_mode,
            })
          handleCloseTemplateModal()
        },
        onPending: handleCloseTemplateModal,
      },
    )
  }

  return (
    <>
      <EducationExpireNotice />
      <div className="relative flex h-0 shrink-0 grow flex-col overflow-hidden bg-background-body">
        <List onCreateLearnDify={createLearnDify} onTryLearnDify={openPreview} />
        {trialEnabled && (
          <TryApp
            handle={previewHandle}
            onCreate={(app) => {
              if (canCreateApp)
                createHandle.openWithPayload({ app, source: 'studio_template_preview' })
            }}
          />
        )}

        <DSLConfirmModal {...appImport.versionConfirm} />
        <TemplateCreateDialog
          canCreateMode={(mode) => mode !== 'completion' || !!allowCompletion}
          handle={createHandle}
          onSubmit={() => previewHandle.close()}
        />

        {retainedTemplateId && (
          <Suspense fallback={null}>
            <ImportFromMarketplaceTemplateModal
              open={isTemplateModalOpen}
              templateId={retainedTemplateId}
              onClose={handleCloseTemplateModal}
              onConfirm={handleMarketplaceTemplateConfirm}
            />
          </Suspense>
        )}
      </div>
    </>
  )
}

export function Apps() {
  return <AppsContent />
}
