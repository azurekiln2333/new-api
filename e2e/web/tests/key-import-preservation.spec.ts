import { randomUUID } from 'node:crypto'

import { expect, test, type Locator, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type Option = { key: string; value: string }
type Token = {
  id: number
  name: string
  status: number
  remain_quota: number
  used_quota: number
  unlimited_quota: boolean
  expired_time: number
  group: string
  model_limits_enabled: boolean
  model_limits: string
  allow_ips: string
  allow_user_quota_query: boolean
}
type ClientCapture = {
  urls: string[]
  fluent: { id: string; baseUrl: string; apiKey: string }[]
}

function keyRow(page: Page, width: number, name: string): Locator {
  const label = page.getByText(name, { exact: true })
  if (width === 1440) return page.getByRole('row').filter({ has: label })
  return page.locator('div.rounded-xl').filter({ has: label }).last()
}

async function openKeyMenu(page: Page, row: Locator, action: string) {
  await row.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: action, exact: true }).click()
}

async function lastLaunch(page: Page): Promise<string> {
  const url = await page.evaluate(() => {
    const state = window as unknown as Window & { keyImportCapture: ClientCapture }
    return state.keyImportCapture.urls.at(-1)
  })
  if (!url) throw new Error('The explicit import did not produce a client URL')
  return url
}

// Supplements the frozen all-14-target suite. All management requests and the
// clipboard use the real app. Only installed-client launch/extension delivery
// is captured at the browser boundary; no application API is intercepted.
for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark']) {
    test(`Key import retains copy, connection JSON, edit, status, rotation and deletion at ${width}px in ${theme}`, async ({ page, context }, testInfo) => {
      test.setTimeout(180_000)
      await page.setViewportSize({ width, height: width === 375 ? 740 : 1000 })
      await page.emulateMedia({ reducedMotion: 'reduce' })
      await context.grantPermissions(['clipboard-read', 'clipboard-write'])
      await loginAsRoot(page)

      const prefix = `import-check-${randomUUID().slice(0, 8)}`
      const initialName = `${prefix}-original`
      const editedName = `${prefix}-edited`
      const model = `${prefix}-model`
      const options = await apiRequest<Option[]>(page, '/api/option/')
      const chats = options.data?.find((option) => option.key === 'Chats')
      if (!chats) throw new Error('Chats option is required')
      const themeSettings = options.data?.find(
        (option) => option.key === 'ThemeSettings'
      ) ?? { key: 'ThemeSettings', value: '' }
      let channelId: number | undefined
      let tokenId: number | undefined
      let tokenDeleted = false
      let reveals = 0
      let rotations = 0
      let deletions = 0
      page.on('request', (request) => {
        const path = new URL(request.url()).pathname
        if (request.method() === 'POST' && /^\/api\/token\/\d+\/key$/.test(path)) {
          reveals += 1
        }
        if (request.method() === 'POST' && path.endsWith('/key/rotate')) {
          rotations += 1
        }
        if (request.method() === 'DELETE' && /^\/api\/token\/\d+\/?$/.test(path)) {
          deletions += 1
        }
      })

      try {
        await apiRequest(page, '/api/option/', {
          method: 'PUT',
          data: {
            key: 'ThemeSettings',
            value: JSON.stringify({
              ...JSON.parse(themeSettings.value || '{}'),
              mode: theme,
            }),
          },
        })
        await apiRequest(page, '/api/option/', {
          method: 'PUT',
          data: {
            key: 'Chats',
            value: JSON.stringify([
              { 'CC Switch': 'ccswitch' },
              { 'Web Client': 'https://client.example.test/?base={address}&key={key}' },
              { FluentRead: 'fluent://config' },
            ]),
          },
        })
        const channel = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name: prefix,
              type: 1,
              key: 'import-preservation-fixture-only',
              models: model,
              group: 'default',
              status: 1,
            },
          },
        })
        channelId = channel.data?.ids[0]
        if (!channelId) throw new Error('The model catalog fixture was not created')
        await apiRequest(page, '/api/token/', {
          method: 'POST',
          data: {
            name: initialName,
            expired_time: -1,
            unlimited_quota: true,
            model_limits_enabled: true,
            model_limits: model,
            allow_ips: '192.0.2.1\n2001:db8::1',
            allow_user_quota_query: true,
            group: 'default',
          },
        })
        // Fixture discovery uses the ordinary list; preserve the search budget
        // for the real UI operations exercised below. Newly created Keys sort first.
        const tokens = await apiRequest<{ items: Token[] }>(page, '/api/token/', {
          params: { p: 1, size: 100 },
        })
        tokenId = tokens.data?.items.find((token) => token.name === initialName)?.id
        if (!tokenId) throw new Error('The Key fixture was not created')
        const before = await apiRequest<Token>(page, `/api/token/${tokenId}`)
        if (!before.data) throw new Error('The Key metadata is unavailable')
        const preserved = {
          id: before.data.id,
          status: before.data.status,
          remain_quota: before.data.remain_quota,
          used_quota: before.data.used_quota,
          unlimited_quota: before.data.unlimited_quota,
          expired_time: before.data.expired_time,
          group: before.data.group,
          model_limits_enabled: before.data.model_limits_enabled,
          model_limits: before.data.model_limits,
          allow_ips: before.data.allow_ips,
          allow_user_quota_query: before.data.allow_user_quota_query,
        }
        const secret = await apiRequest<{ key: string }>(page, `/api/token/${tokenId}/key`, {
          method: 'POST',
        })
        if (!secret.data?.key) throw new Error('The fixture Key cannot be revealed')
        const originalKey = `sk-${secret.data.key}`
        const status = await apiRequest<{ system_name: string; server_address: string }>(page, '/api/status')
        const serverAddress = status.data?.server_address || new URL(page.url()).origin
        const rootAddress = serverAddress.replace(/\/+$/, '').replace(/\/(?:v1|v1beta)$/i, '')
        const siteName = status.data?.system_name || 'New API'

        await page.addInitScript((color) => {
          localStorage.setItem('newapi:theme:v1:mode', color)
          const state = window as unknown as Window & { keyImportCapture: ClientCapture }
          state.keyImportCapture = { urls: [], fluent: [] }
          window.open = ((url?: string | URL) => {
            state.keyImportCapture.urls.push(String(url))
            return null
          }) as typeof window.open
        }, theme)
        await page.goto('/keys')
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))
        await page.getByPlaceholder('Filter by name...', { exact: true }).fill(`${prefix}%`)
        let row = keyRow(page, width, initialName)
        await expect(row).toBeVisible()
        const importButton = row.getByRole('button', { name: 'Import configuration', exact: true })
        await importButton.hover()
        expect(reveals).toBe(0)
        await page.screenshot({
          path: testInfo.outputPath(`key-actions-${width}-${theme}.png`),
          animations: 'disabled',
          fullPage: true,
        })
        await importButton.click()
        let dialog = page.getByRole('dialog', { name: 'Import configuration', exact: true })
        await expect(dialog.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue(`${siteName}_${initialName}`)
        await expect.poll(() => reveals).toBe(1)
        expect(await page.content()).not.toContain(originalKey)
        expect(await page.evaluate(() => (window as unknown as Window & { keyImportCapture: ClientCapture }).keyImportCapture.urls)).toEqual([])
        await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
        await expect(dialog).toHaveCount(0)

        await importButton.click()
        dialog = page.getByRole('dialog', { name: 'Import configuration', exact: true })
        await dialog.getByRole('combobox', { name: 'Target application', exact: true }).click()
        await page.getByRole('option', { name: 'OpenCode', exact: true }).click()
        await dialog.getByRole('combobox', { name: 'API format', exact: true }).click()
        await page.getByRole('option', { name: 'Anthropic Messages', exact: true }).click()
        await dialog.getByRole('button', { name: 'Open CC Switch', exact: true }).click()
        await expect(dialog).toBeVisible()
        expect(await page.evaluate(() => (window as unknown as Window & { keyImportCapture: ClientCapture }).keyImportCapture.urls)).toEqual([])
        const primary = dialog.getByRole('combobox', { name: 'Primary Model', exact: true })
        await primary.click()
        await primary.fill(model)
        await page.getByRole('option', { name: model, exact: true }).click()
        await expect(primary).toHaveValue(model)
        await expect(page.getByRole('listbox')).toHaveCount(0)
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
        const bounds = await dialog.boundingBox()
        if (!bounds) throw new Error('The import dialog is not visible')
        expect(bounds.x).toBeGreaterThanOrEqual(0)
        expect(bounds.y).toBeGreaterThanOrEqual(0)
        expect(bounds.x + bounds.width).toBeLessThanOrEqual(width)
        expect(bounds.y + bounds.height).toBeLessThanOrEqual(width === 375 ? 740 : 1000)
        await dialog.screenshot({
          path: testInfo.outputPath(`key-import-opencode-${width}-${theme}.png`),
          animations: 'disabled',
        })
        await dialog.getByRole('button', { name: 'Open CC Switch', exact: true }).click()
        await expect(dialog).toHaveCount(0)
        const imported = new URL(await lastLaunch(page))
        expect(imported.searchParams.get('app')).toBe('opencode')
        expect(imported.searchParams.get('apiFormat')).toBe('anthropic')
        expect(imported.searchParams.get('endpoint')).toBe(`${rootAddress}/v1`)
        expect(imported.searchParams.get('model')).toBe(model)
        expect(imported.searchParams.get('apiKey')).toBe(originalKey)

        await importButton.click()
        dialog = page.getByRole('dialog', { name: 'Import configuration', exact: true })
        await dialog.getByRole('combobox', { name: 'Import target', exact: true }).click()
        await expect(page.getByRole('option', { name: 'CC Switch', exact: true })).toHaveCount(1)
        await page.getByRole('option', { name: 'Web Client', exact: true }).click()
        await expect(dialog.getByRole('combobox')).toHaveCount(1)
        await dialog.getByRole('button', { name: 'Import', exact: true }).click()
        await expect(dialog).toHaveCount(0)
        const webClient = new URL(await lastLaunch(page))
        expect(webClient.origin).toBe('https://client.example.test')
        expect(webClient.searchParams.get('base')).toBe(serverAddress)
        expect(webClient.searchParams.get('key')).toBe(originalKey)

        await page.evaluate(() => {
          const container = document.createElement('div')
          container.id = 'fluent-new-api-container'
          container.addEventListener('fluent:prefill', (event) => {
            const state = window as unknown as Window & { keyImportCapture: ClientCapture }
            state.keyImportCapture.fluent.push((event as CustomEvent).detail)
          })
          document.body.appendChild(container)
        })
        await importButton.click()
        dialog = page.getByRole('dialog', { name: 'Import configuration', exact: true })
        await dialog.getByRole('combobox', { name: 'Import target', exact: true }).click()
        await page.getByRole('option', { name: 'FluentRead', exact: true }).click()
        await expect(dialog.getByRole('combobox')).toHaveCount(1)
        await dialog.getByRole('button', { name: 'Import', exact: true }).click()
        await expect(dialog).toHaveCount(0)
        expect(await page.evaluate(() => (window as unknown as Window & { keyImportCapture: ClientCapture }).keyImportCapture.fluent)).toEqual([
          { id: 'new-api', baseUrl: serverAddress, apiKey: originalKey },
        ])
        expect(await page.evaluate(() => (window as unknown as Window & { keyImportCapture: ClientCapture }).keyImportCapture.urls.length)).toBe(2)

        await openKeyMenu(page, row, 'Copy Key')
        await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(originalKey)
        await openKeyMenu(page, row, 'Copy Connection Info')
        await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(JSON.stringify({
          _type: 'newapi_channel_conn', key: originalKey, url: serverAddress,
        }))
        expect(reveals).toBe(1)

        await row.getByRole('button', { name: 'Disable', exact: true }).click()
        await expect(row.getByRole('button', { name: 'Enable', exact: true })).toBeVisible()
        const disabled = await apiRequest<Token>(page, `/api/token/${tokenId}`)
        expect(disabled.data?.status).toBe(2)
        await row.getByRole('button', { name: 'Enable', exact: true }).click()
        await expect(row.getByRole('button', { name: 'Disable', exact: true })).toBeVisible()
        expect(reveals).toBe(1)

        await row.getByRole('button', { name: 'Edit', exact: true }).click()
        const editor = page.getByRole('dialog', { name: 'Update API Key', exact: true })
        const save = editor.getByRole('button', { name: 'Save changes', exact: true })
        await expect(save).toBeEnabled()
        await editor.getByRole('textbox', { name: 'Name', exact: true }).fill(editedName)
        await save.click()
        await expect(editor).toHaveCount(0)
        row = keyRow(page, width, editedName)
        await expect(row).toBeVisible()
        await page.reload()
        await page.getByPlaceholder('Filter by name...', { exact: true }).fill(`${prefix}%`)
        row = keyRow(page, width, editedName)
        await expect(row).toBeVisible()
        const edited = await apiRequest<Token>(page, `/api/token/${tokenId}`)
        expect(edited.data).toMatchObject({ ...preserved, name: editedName })

        await openKeyMenu(page, row, 'Rotate Key')
        let rotation = page.getByRole('alertdialog', { name: 'Rotate API key', exact: true })
        await rotation.getByRole('button', { name: 'Cancel', exact: true }).click()
        await expect(rotation).toHaveCount(0)
        expect(rotations).toBe(0)
        await openKeyMenu(page, row, 'Copy Key')
        await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(originalKey)
        await openKeyMenu(page, row, 'Rotate Key')
        rotation = page.getByRole('alertdialog', { name: 'Rotate API key', exact: true })
        const rotatedResponse = page.waitForResponse((response) =>
          response.request().method() === 'POST' &&
          new URL(response.url()).pathname === `/api/token/${tokenId}/key/rotate`
        )
        await rotation.getByRole('button', { name: 'Rotate', exact: true }).click()
        const response = await rotatedResponse
        expect(response.ok()).toBe(true)
        const rotated = await response.json() as {
          success: boolean; data?: { key: string; token: Token }
        }
        expect(rotated.success).toBe(true)
        if (!rotated.data?.key) throw new Error('The rotation returned no replacement Key')
        const replacement = `sk-${rotated.data.key}`
        expect(replacement).not.toBe(originalKey)
        expect(rotated.data.token).toMatchObject({ ...preserved, name: editedName })
        const replacementDialog = page.getByRole('alertdialog', { name: 'New API key', exact: true })
        await expect(replacementDialog.getByText(replacement, { exact: true })).toBeVisible()
        await replacementDialog.getByRole('button', { name: 'Copy Key', exact: true }).click()
        await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(replacement)
        await replacementDialog.getByRole('button', { name: 'Done', exact: true }).click()
        await expect(replacementDialog).toHaveCount(0)
        expect(await page.content()).not.toContain(replacement)
        expect(rotations).toBe(1)
        await row.getByRole('button', { name: 'Import configuration', exact: true }).click()
        dialog = page.getByRole('dialog', { name: 'Import configuration', exact: true })
        await expect(dialog.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue(`${siteName}_${editedName}`)
        await dialog.getByRole('button', { name: 'Open CC Switch', exact: true }).click()
        await expect(dialog).toHaveCount(0)
        expect(new URL(await lastLaunch(page)).searchParams.get('apiKey')).toBe(replacement)
        await openKeyMenu(page, row, 'Copy Connection Info')
        await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(JSON.stringify({
          _type: 'newapi_channel_conn', key: replacement, url: serverAddress,
        }))

        await openKeyMenu(page, row, 'Delete')
        let deletion = page.getByRole('alertdialog', { name: 'Are you sure?', exact: true })
        await deletion.getByRole('button', { name: 'Cancel', exact: true }).click()
        await expect(deletion).toHaveCount(0)
        expect(deletions).toBe(0)
        await expect(row).toBeVisible()
        await openKeyMenu(page, row, 'Delete')
        deletion = page.getByRole('alertdialog', { name: 'Are you sure?', exact: true })
        const deleteResponse = page.waitForResponse((result) =>
          result.request().method() === 'DELETE' &&
          new URL(result.url()).pathname === `/api/token/${tokenId}` &&
          result.ok()
        )
        await deletion.getByRole('button', { name: 'Delete', exact: true }).click()
        const removed = await (await deleteResponse).json() as { success: boolean }
        expect(removed.success).toBe(true)
        tokenDeleted = true
        await expect(deletion).toHaveCount(0)
        await expect(row).toHaveCount(0)
        await page.reload()
        await page.getByPlaceholder('Filter by name...', { exact: true }).fill(`${prefix}%`)
        await expect(keyRow(page, width, editedName)).toHaveCount(0)
        const remaining = await apiRequest<{ items: Token[] }>(page, '/api/token/', {
          params: { p: 1, size: 100 },
        })
        expect(remaining.data?.items.filter((token) => token.name.startsWith(prefix))).toEqual([])
      } finally {
        try {
          if (tokenId && !tokenDeleted) {
            await apiRequest(page, `/api/token/${tokenId}`, { method: 'DELETE' })
          } else if (!tokenId) {
            // Creation can succeed before the follow-up list rejects. Recover
            // the uniquely named fixture so that failure cannot orphan a Key.
            const leftovers = await apiRequest<{ items: Token[] }>(page, '/api/token/', {
              params: { p: 1, size: 100 },
            })
            for (const token of leftovers.data?.items ?? []) {
              if (token.name.startsWith(prefix)) {
                await apiRequest(page, `/api/token/${token.id}`, { method: 'DELETE' })
              }
            }
          }
        } finally {
          try {
            if (channelId) {
              await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
            }
          } finally {
            await apiRequest(page, '/api/option/batch', {
              method: 'PUT', data: { options: [chats, themeSettings] },
            })
          }
        }
      }
    })
  }
}
