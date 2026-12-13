import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const targets = [
  ['Claude Code', 'claude', 'anthropic', ''],
  ['Codex', 'codex', 'openai_responses', '/v1'],
  ['Gemini CLI', 'gemini', 'gemini_native', ''],
  ['Claude Desktop', 'claude-desktop', 'anthropic', ''],
  ['Antigravity CLI', 'agy', 'gemini_native', ''],
  ['Grok Build', 'grokbuild', 'openai_responses', '/v1'],
  ['OpenCode', 'opencode', 'openai_chat', '/v1'],
  ['OpenClaw', 'openclaw', 'openai_chat', '/v1'],
  ['Hermes', 'hermes', 'openai_chat', '/v1'],
  ['Pi', 'pi', 'openai_chat', '/v1'],
  ['MiniMax Code', 'mcode', 'openai_chat', '/v1'],
  ['Kimi', 'kimi', 'openai_chat', '/v1'],
  ['DeepSeek Harness', 'dsh', 'openai_chat', '/v1'],
  ['OMP', 'omp', 'openai_chat', '/v1'],
] as const

type TokenList = { items: { id: number; name: string }[] }
type Option = { key: string; value: string }

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark']) {
    test(`Key import preserves all 14 targets and existing Key actions at ${width}px in ${theme}`, async ({ page, context }, testInfo) => {
      test.setTimeout(180_000)
      await page.setViewportSize({ width, height: 1000 })
      await loginAsRoot(page)
      const prefix = `import-${randomUUID().slice(0, 8)}`
      const model = `${prefix}-model`
      const options = await apiRequest<Option[]>(page, '/api/option/')
      const chats = options.data?.find((option) => option.key === 'Chats')
      const themeSettings = options.data?.find((option) => option.key === 'ThemeSettings') ?? {
        key: 'ThemeSettings',
        value: '',
      }
      if (!chats) throw new Error('Chats option is required')
      let tokenId: number | undefined
      let channelId: number | undefined

      try {
        await apiRequest(page, '/api/option/', {
          method: 'PUT',
          data: { key: 'ThemeSettings', value: JSON.stringify({
            ...JSON.parse(themeSettings.value || '{}'), mode: theme,
          }) },
        })
        await apiRequest(page, '/api/option/', {
          method: 'PUT',
          data: { key: 'Chats', value: JSON.stringify([
            { CherryStudio: 'cherrystudio://providers/import?config={cherryConfig}' },
            { 'Web Client': 'https://chat.example.test/?base={address}&key={key}' },
            { FluentRead: 'fluent://config' },
          ]) },
        })
        const channel = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST',
          data: { mode: 'single', channel: { name: prefix, type: 1, key: 'import-fixture-only', models: model, group: 'default', status: 1 } },
        })
        channelId = channel.data?.ids[0]
        if (!channelId) throw new Error('A channel is required for the model catalog')
        await apiRequest(page, '/api/token/', {
          method: 'POST',
          data: { name: prefix, expired_time: -1, unlimited_quota: true, model_limits_enabled: false, group: 'default' },
        })
        // Fixture lookup must not consume the real UI's per-user search quota.
        const tokens = await apiRequest<TokenList>(page, '/api/token/', { params: { p: 1, size: 100 } })
        tokenId = tokens.data?.items.find((token) => token.name === prefix)?.id
        if (!tokenId) throw new Error('The import fixture Key was not created')
        const revealed = await apiRequest<{ key: string }>(page, `/api/token/${tokenId}/key`, { method: 'POST' })
        const realKey = `sk-${revealed.data?.key}`
        const status = await apiRequest<{ system_name: string; server_address: string }>(page, '/api/status')
        const root = (status.data?.server_address || new URL(page.url()).origin).replace(/\/+$/, '').replace(/\/v1$/, '')
        const siteName = status.data?.system_name || 'New API'
        await page.addInitScript((color) => {
          localStorage.setItem('newapi:theme:v1:mode', color)
          window.open = ((url?: string | URL) => {
            const imports = window as unknown as Window & { importUrls?: string[] }
            imports.importUrls ??= []
            imports.importUrls.push(String(url))
            return null
          }) as typeof window.open
        }, theme)
        await page.goto('/keys')
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))
        await page.getByPlaceholder('Filter by name...', { exact: true }).fill(prefix)
        const row = width === 1440
          ? page.getByRole('row').filter({ hasText: prefix })
          : page.locator('div.rounded-xl').filter({ has: page.getByText(prefix, { exact: true }) }).last()
        const importButton = row.getByRole('button', { name: 'Import configuration', exact: true })
        await expect(importButton).toBeVisible()
        for (const [label, app, apiFormat, path] of targets) {
          await importButton.click()
          const dialog = page.getByRole('dialog', { name: 'Import configuration', exact: true })
          await expect(dialog.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue(`${siteName}_${prefix}`)
          await dialog.getByRole('combobox', { name: 'Target application', exact: true }).click()
          await page.getByRole('option', { name: label, exact: true }).click()
          const modelInput = dialog.getByRole('combobox', { name: 'Primary Model', exact: true })
          if (['pi', 'mcode', 'kimi', 'dsh', 'omp'].includes(app)) {
            const count = await page.evaluate(() => (window as unknown as Window & { importUrls?: string[] }).importUrls?.length ?? 0)
            await dialog.getByRole('button', { name: 'Open CC Switch', exact: true }).click()
            await expect(dialog).toBeVisible()
            expect(await page.evaluate(() => (window as unknown as Window & { importUrls?: string[] }).importUrls?.length ?? 0)).toBe(count)
          }
          await modelInput.click()
          await modelInput.fill(model)
          await page.getByRole('option', { name: model, exact: true }).click()
          await expect(modelInput).toHaveValue(model)
          await expect(dialog).toBeVisible()
          await expect(page.getByText(realKey, { exact: true })).toHaveCount(0)
          if (app === 'omp') {
            await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
            const bounds = await dialog.boundingBox()
            expect(bounds).not.toBeNull()
            expect(bounds!.x).toBeGreaterThanOrEqual(0)
            expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(width)
            await dialog.screenshot({ path: testInfo.outputPath(`key-import-${width}-${theme}.png`), animations: 'disabled' })
          }
          await dialog.getByRole('button', { name: 'Open CC Switch', exact: true }).click()
          await expect(dialog).toHaveCount(0)
          const imported = new URL(await page.evaluate(() => (window as unknown as Window & { importUrls: string[] }).importUrls.at(-1)!))
          expect(imported.protocol).toBe('ccswitch:')
          expect(imported.searchParams.get('resource')).toBe('provider')
          expect(imported.searchParams.get('app')).toBe(app)
          expect(imported.searchParams.get('endpoint')).toBe(`${root}${path}`)
          expect(imported.searchParams.get('apiFormat')).toBe(apiFormat)
          expect(imported.searchParams.get('model')).toBe(model)
          expect(imported.searchParams.get('apiKey')).toBe(realKey)
        }
        await importButton.click()
        const dialog = page.getByRole('dialog', { name: 'Import configuration', exact: true })
        await dialog.getByRole('combobox', { name: 'Import target', exact: true }).click()
        await page.getByRole('option', { name: 'CherryStudio', exact: true }).click()
        await expect(dialog.getByRole('combobox')).toHaveCount(1)
        await dialog.getByRole('button', { name: 'Import', exact: true }).click()
        await expect(dialog).toHaveCount(0)
        const cherry = new URL(await page.evaluate(() => (window as unknown as Window & { importUrls: string[] }).importUrls.at(-1)!))
        expect(cherry.protocol).toBe('cherrystudio:')
        expect(JSON.parse(Buffer.from(cherry.searchParams.get('config')!, 'base64').toString('utf8')).apiKey).toBe(realKey)
        await row.getByRole('button', { name: 'Open menu', exact: true }).click()
        await expect(page.getByRole('menuitem', { name: 'Chat', exact: true })).toHaveCount(0)
        for (const name of ['Copy Key', 'Copy Connection Info', 'Rotate Key', 'Delete']) {
          await expect(page.getByRole('menuitem', { name, exact: true })).toBeVisible()
        }
        await context.grantPermissions(['clipboard-read', 'clipboard-write'])
        await page.getByRole('menuitem', { name: 'Copy Connection Info', exact: true }).click()
        await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(JSON.stringify({ _type: 'newapi_channel_conn', key: realKey, url: status.data?.server_address || new URL(page.url()).origin }))
      } finally {
        try {
          if (tokenId) await apiRequest(page, `/api/token/${tokenId}`, { method: 'DELETE' })
        } finally {
          try {
            if (channelId) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
          } finally {
            await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options: [chats, themeSettings] } })
          }
        }
      }
    })
  }
}
