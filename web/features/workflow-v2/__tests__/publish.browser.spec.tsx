import { page, userEvent } from 'vite-plus/test/browser'
import { render } from 'vitest-browser-react'
import { createConsoleQueryWrapper } from '@/test/console/query-data'
import { QueryClientTestProvider } from '@/test/console/query-provider'
import { apiError, hold, setupFakeApi } from '@/test/fake-api'
import { Publish } from '../draft-controls'

const response = { result: 'success', created_at: 123 }
const post = vi.fn(() => response)
setupFakeApi({ console: { apps: { byAppId: { workflows: { publish: { post } } } } } })

async function openPublish() {
  const { queryClient } = createConsoleQueryWrapper()
  await render(
    <QueryClientTestProvider queryClient={queryClient}>
      <Publish appId="be304713-4fcd-4f46-a186-f7de7145da91" name="Test app" disabled={false} />
    </QueryClientTestProvider>,
  )
  const options = { name: 'workflow.common.publish', exact: true }
  const trigger = page.getByRole('button', options)
  await trigger.click()
  const dialog = page.getByRole('alertdialog')
  const confirm = dialog.getByRole('button', options)
  return { dialog, confirm }
}

it('keeps a pending publish open and closes it after exactly one successful request', async () => {
  const { dialog, confirm } = await openPublish()
  const request = hold(post)
  await confirm.click()
  await request.arrived
  try {
    await expect.element(confirm).toBeDisabled()
    await expect
      .element(dialog.getByRole('button', { name: 'common.operation.cancel' }))
      .toBeDisabled()
    await userEvent.keyboard('{Enter}{Escape}')
    await expect.element(dialog).toBeVisible()
  } finally {
    request.resolve(response)
  }
  await expect.element(dialog).not.toBeInTheDocument()
  expect(post).toHaveBeenCalledTimes(1)
})

it('shows a publish error inside the dialog and allows a retry', async () => {
  post.mockImplementationOnce(() => {
    throw apiError({ status: 400, code: 'bad_request', message: 'Publication rejected' })
  })
  const { dialog, confirm } = await openPublish()
  await confirm.click()
  await expect.element(dialog.getByRole('alert')).toBeVisible()
  await expect.element(confirm).toBeEnabled()
  await confirm.click()
  await expect.element(dialog).not.toBeInTheDocument()
  expect(post).toHaveBeenCalledTimes(2)
})
