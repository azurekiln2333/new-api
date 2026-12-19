import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'

import { loginAsRoot } from './helpers/auth'

const disabledMessage = 'External API maintenance: try again shortly.'

test('external API switch and custom error rules save, enforce, and reload', async ({ page }) => {
  await loginAsRoot(page)
  const original = await apiRequest<Array<{ key: string; value: string }>>(
    page,
    '/api/option/'
  )
  const originalEnabled =
    original.data?.find((option) => option.key === 'RelayApiEnabled')?.value ?? 'true'
  const originalMessage =
    original.data?.find((option) => option.key === 'RelayApiDisabledMessage')?.value ??
    ''
  const originalRules =
    original.data?.find((option) => option.key === 'UpstreamErrorCustomRules')?.value ||
    '[]'

  try {
    // Custom error rules: fill the 100-round preset and verify persistence.
    await page.goto('/system-settings/request-policies/custom-rules')
    await expect(page.getByRole('heading', { name: 'Custom error rules' })).toBeVisible()
    await expect(page.getByText('No custom rules yet.')).toBeVisible()
    const savedRules = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === '/api/option/request_policy' &&
        response.request().method() === 'PATCH'
    )
    await page.getByRole('button', { name: 'Fill 100-round preset' }).click()
    const savedResponse = await savedRules
    expect(await savedResponse.text(), String(savedResponse.status())).toContain('"success":true')
    await expect(page.getByText('Turn limit')).toBeVisible()
    await page.reload()
    await expect(page.getByText('Turn limit')).toBeVisible()
    await expect(page.getByText(/conversation_turn_limit/)).toBeVisible()

    // External API switch: disable with confirmation, then verify the gateway.
    await page.goto('/system-settings/request-policies/external-api')
    const toggle = page.getByRole('switch', { name: 'External API is open' })
    await expect(toggle).toBeVisible()
    await toggle.click()
    const dialog = page.getByRole('alertdialog')
    await expect(dialog).toBeVisible()
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(page.getByRole('switch', { name: 'External API is open' })).toBeVisible()

    await page.getByRole('switch', { name: 'External API is open' }).click()
    const offResponse = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === '/api/option/request_policy' &&
        response.request().method() === 'PATCH'
    )
    await page.getByRole('button', { name: 'Turn off' }).click()
    const offPayload = (await (await offResponse).json()) as { success: boolean }
    expect(offPayload.success).toBe(true)
    await expect(page.getByRole('switch', { name: 'External API is turned off' })).toBeVisible()

    const message = page.getByRole('textbox', {
      name: 'Message shown when the external API is turned off',
    })
    await message.fill(disabledMessage)
    const messageResponse = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === '/api/option/request_policy' &&
        response.request().method() === 'PATCH'
    )
    await page.getByRole('button', { name: 'Save Changes' }).click()
    expect((await messageResponse).ok()).toBe(true)

    await page.reload()
    await expect(page.getByRole('switch', { name: 'External API is turned off' })).toBeVisible()
    await expect(
      page.getByRole('textbox', {
        name: 'Message shown when the external API is turned off',
      })
    ).toHaveValue(disabledMessage)

    const blocked = await page.request.get('/v1/models')
    expect(blocked.status()).toBe(503)
    const blockedBody = (await blocked.json()) as {
      error?: { code?: string; message?: string; type?: string }
    }
    expect(blockedBody.error?.code).toBe('relay_api_disabled')
    expect(blockedBody.error?.message).toContain(disabledMessage)

    // Turn back on and verify the gateway recovers immediately.
    await page.getByRole('switch', { name: 'External API is turned off' }).click()
    const onResponse = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === '/api/option/request_policy' &&
        response.request().method() === 'PATCH'
    )
    expect((await onResponse).ok()).toBe(true)
    await expect(page.getByRole('switch', { name: 'External API is open' })).toBeVisible()

    const allowed = await page.request.get('/v1/models')
    expect(allowed.status()).not.toBe(503)
  } finally {
    const restoreOptions: Record<string, string> = {
      RelayApiEnabled: originalEnabled === 'false' ? 'false' : 'true',
    }
    if (originalMessage) restoreOptions.RelayApiDisabledMessage = originalMessage
    if (originalRules && originalRules !== '[]') {
      restoreOptions.UpstreamErrorCustomRules = originalRules
    }
    const restore = await apiRequest(page, '/api/option/request_policy', {
      method: 'PATCH',
      data: { options: restoreOptions },
    })
    expect(restore.success).toBe(true)
  }
})
