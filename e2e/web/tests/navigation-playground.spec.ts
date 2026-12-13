import { randomUUID } from 'node:crypto'
import { readFile } from 'node:fs/promises'

import { expect, test } from '@playwright/test'
import type { Locator, Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SavedOption = { key: string; value: string }
type SavedIndex = {
  activeId: string | null
  conversations: { id: string; title: string; projectId?: string }[]
  projects: { id: string; name: string }[]
}

async function readSavedIndex(page: Page, ownerId: number): Promise<SavedIndex> {
  return page.evaluate((id) => {
    const raw = localStorage.getItem(`playground_conversations:${id}`)
    if (!raw) throw new Error('The current account has no saved conversation index')
    return JSON.parse(raw).data
  }, ownerId)
}

async function importChats(
  page: Page,
  panel: Locator,
  file: { name: string; mimeType: string; buffer: Buffer }
): Promise<void> {
  const chooserEvent = page.waitForEvent('filechooser')
  await panel.getByRole('button', { name: 'New project', exact: true }).focus()
  await page.keyboard.press('Tab')
  await expect(panel.getByRole('button', { name: 'Import chats', exact: true })).toBeFocused()
  await page.keyboard.press('Enter')
  await (await chooserEvent).setFiles(file)
}

async function saveSidebarModules(page: Page): Promise<void> {
  const saved = page.waitForResponse((response) =>
    new URL(response.url()).pathname === '/api/option/' &&
    response.request().method() === 'PUT'
  )
  await page.getByRole('button', { name: 'Save sidebar modules', exact: true }).click()
  expect((await (await saved).json() as { success: boolean }).success).toBe(true)
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`Playground keyboard creation and ZIP/JSON round trips at ${width}px in ${theme}`, async ({ page }, testInfo) => {
      test.setTimeout(120_000)
      await page.setViewportSize({ width, height: 1000 })
      await loginAsRoot(page)
      const channelIds: number[] = []
      let chatPosts = 0
      page.on('request', (request) => {
        if (new URL(request.url()).pathname === '/pg/chat/completions' && request.method() === 'POST') {
          chatPosts += 1
        }
      })
      try {
        // This spec is independently runnable against a fresh SQLite server.
        // A real enabled channel supplies the model; no catalog response or
        // successful relay response is fabricated, and no chat is submitted.
        const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name: `navigation-playground-${randomUUID()}`,
              type: 1,
              status: 1,
              key: 'sk-e2e-navigation-playground',
              models: 'gpt-4o',
              group: 'default',
              base_url: 'http://127.0.0.1:1',
            },
          },
        })
        channelIds.push(...(created.data?.ids ?? []))
        expect(channelIds).toHaveLength(1)
        const self = await apiRequest<{ id: number }>(page, '/api/user/self')
        const ownerId = self.data?.id
        if (!ownerId) throw new Error('The signed-in account is required')
        await page.evaluate(({ id, selectedTheme }) => {
          localStorage.setItem('newapi:theme:v1:mode', selectedTheme)
          localStorage.setItem(`playground_config:${id}`, JSON.stringify({
            version: 1,
            data: { group: 'default', model: 'gpt-4o', stream: false, web_search: false },
          }))
        }, { id: ownerId, selectedTheme: theme })
        await page.goto('/playground')
        await expect(page.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
        const composer = page.getByPlaceholder('Ask anything', { exact: true })
        const composerForm = page.locator('form').filter({ has: composer })
        const search = composerForm.getByRole('button', { name: 'Search', exact: true })
        await expect(composerForm).toHaveCount(1)
        await expect(search).toBeEnabled()
        const panel = width === 375
          ? page.getByRole('dialog', { name: 'Chat history', exact: true })
          : page.locator('aside').filter({ has: page.getByRole('heading', { name: 'Chats', exact: true }) })
        const openHistory = async () => {
          if (width === 375) {
            await page.getByRole('button', { name: 'Open chat list', exact: true }).focus()
            await page.keyboard.press('Enter')
          }
          await expect(panel).toBeVisible()
        }
        const expectComposerFocus = async () => {
          if (width === 375) await expect(panel).not.toBeVisible()
          await expect(composer).toBeFocused()
        }
        await openHistory()
        const legacy = {
          version: 1,
          exportedAt: '2026-12-12T00:00:00.000Z',
          configurationScope: 'playground',
          sessions: [{
            id: 'legacy-chat',
            title: 'Legacy archive chat',
            createdAt: 1700000000000,
            updatedAt: 1700000000000,
            messages: [{ key: 'legacy-message', from: 'user', versions: [{ id: 'legacy-version', content: 'Legacy imported content' }] }],
            model: '',
            parameters: { stream: false, temperature: 0 },
            parameterEnabled: { temperature: false },
          }],
        }
        await importChats(page, panel, {
          name: 'legacy.json',
          mimeType: 'application/json',
          buffer: Buffer.from(JSON.stringify(legacy)),
        })
        await panel.getByRole('button', { name: /^Legacy archive chat/ }).click()
        if (width === 375) await expect(panel).not.toBeVisible()
        await expect(page.getByText('Legacy imported content', { exact: true })).toBeVisible()

        // B1: the real top action must persist an ungrouped chat, not a React
        // click event as projectId. Start from a nonempty imported history.
        const beforeToolbar = await readSavedIndex(page, ownerId)
        await openHistory()
        const toolbarCreate = panel.getByRole('button', { name: 'New chat', exact: true })
        await toolbarCreate.focus()
        await page.keyboard.press('Enter')
        await expectComposerFocus()
        const afterToolbar = await readSavedIndex(page, ownerId)
        expect(afterToolbar.conversations).toHaveLength(beforeToolbar.conversations.length + 1)
        expect(afterToolbar.activeId).not.toBe(beforeToolbar.activeId)
        expect(afterToolbar.conversations.find((chat) => chat.id === afterToolbar.activeId))
          .not.toHaveProperty('projectId')
        await page.reload()
        await expect(search).toBeEnabled()
        expect(await readSavedIndex(page, ownerId)).toEqual(afterToolbar)

        // The compact row's Tab order is New chat -> New project -> Import.
        await openHistory()
        await toolbarCreate.focus()
        await page.keyboard.press('Tab')
        await expect(panel.getByRole('button', { name: 'New project', exact: true })).toBeFocused()
        await page.keyboard.press('Space')
        const projectDialog = page.getByRole('dialog', { name: 'New project', exact: true })
        await projectDialog.getByLabel('Project name', { exact: true }).fill('Archive project')
        await projectDialog.getByLabel('Project name', { exact: true }).press('Enter')
        await expect(projectDialog).not.toBeVisible()
        await expect(panel.getByRole('button', { name: 'New project', exact: true })).toBeFocused()
        const project = panel.locator('[data-slot="collapsible"]').filter({
          has: page.getByRole('button', { name: /^Archive project\s*\d+$/ }),
        })
        const header = project.getByRole('button', { name: /^Archive project\s*\d+$/ })
        await expect(header).toHaveAttribute('aria-expanded', 'true')
        const savedProject = (await readSavedIndex(page, ownerId)).projects.find((item) => item.name === 'Archive project')
        if (!savedProject) throw new Error('The new project was not persisted')

        // C1/P2: collapse with Space, Tab to +, create with Enter. The mobile
        // Sheet closes itself and the composer receives focus without Escape.
        await header.focus()
        await page.keyboard.press('Space')
        await expect(header).toHaveAttribute('aria-expanded', 'false')
        await page.keyboard.press('Tab')
        await expect(project.getByRole('button', { name: 'New chat', exact: true })).toBeFocused()
        await page.keyboard.press('Enter')
        await expectComposerFocus()
        const afterPlus = await readSavedIndex(page, ownerId)
        expect(afterPlus.conversations.find((chat) => chat.id === afterPlus.activeId))
          .toMatchObject({ projectId: savedProject.id })
        expect(afterPlus.activeId).not.toBe(afterToolbar.activeId)
        await openHistory()
        await expect(header).toHaveAttribute('aria-expanded', 'true')
        await expect(project.getByRole('checkbox', { name: 'Select chat: New chat', exact: true })).toHaveCount(1)

        // The project menu is independently keyboard reachable and creates a
        // second owned chat instead of reusing the active empty project chat.
        await header.focus()
        await page.keyboard.press('Space')
        await page.keyboard.press('Tab')
        await page.keyboard.press('Tab')
        const projectMenu = project.getByRole('button', { name: 'More options', exact: true }).first()
        await expect(projectMenu).toBeFocused()
        await page.keyboard.press('Enter')
        await page.getByRole('menuitem', { name: 'New chat', exact: true }).focus()
        await page.keyboard.press('Space')
        await expect(page.getByRole('menu')).not.toBeVisible()
        await expectComposerFocus()
        const afterMenu = await readSavedIndex(page, ownerId)
        expect(afterMenu.conversations).toHaveLength(afterPlus.conversations.length + 1)
        expect(afterMenu.activeId).not.toBe(afterPlus.activeId)
        expect(afterMenu.conversations.find((chat) => chat.id === afterMenu.activeId))
          .toMatchObject({ projectId: savedProject.id })
        await page.reload()
        await expect(search).toBeEnabled()
        expect(await readSavedIndex(page, ownerId)).toEqual(afterMenu)
        await composer.fill('Keep this draft through import')
        await openHistory()
        await expect(header).toHaveAttribute('aria-expanded', 'true')
        await expect(project.getByRole('checkbox', { name: 'Select chat: New chat', exact: true })).toHaveCount(2)
        await expect.poll(() => panel.evaluate((element) => {
          const bounds = element.getBoundingClientRect()
          return element.scrollWidth <= element.clientWidth + 1 && bounds.left >= -1 && bounds.right <= innerWidth + 1
        })).toBe(true)
        await page.screenshot({ path: testInfo.outputPath(`playground-history-${width}-${theme}.png`), fullPage: true })

        await header.click()
        await expect(header).toHaveAttribute('aria-expanded', 'false')
        await projectMenu.click()
        const downloadEvent = page.waitForEvent('download')
        await page.getByRole('menuitem', { name: 'Export project', exact: true }).click()
        const download = await downloadEvent
        expect(download.suggestedFilename()).toMatch(/\.zip$/)
        const downloadPath = await download.path()
        if (!downloadPath) throw new Error('ZIP download has no saved path')
        const zipBytes = await readFile(downloadPath)
        expect(zipBytes.subarray(0, 2).toString()).toBe('PK')
        await importChats(page, panel, { name: 'project.zip', mimeType: 'application/zip', buffer: zipBytes })
        await expect(page.getByText('Imported 2 chats', { exact: true })).toBeVisible()
        await expect(panel.getByRole('button', { name: /^Archive project\s*\d+$/ })).toHaveCount(2)
        const afterImport = await readSavedIndex(page, ownerId)
        expect(afterImport.activeId).toBe(afterMenu.activeId)
        expect(afterImport.conversations).toHaveLength(afterMenu.conversations.length + 2)
        expect(afterImport.projects).toHaveLength(2)
        if (width === 375) {
          await page.keyboard.press('Escape')
          await expect(panel).not.toBeVisible()
        }
        await expect(composer).toHaveValue('Keep this draft through import')
        await openHistory()
        await panel.getByRole('button', { name: /^Legacy archive chat/ }).click()
        if (width === 375) await expect(panel).not.toBeVisible()
        await expect(page.getByText('Legacy imported content', { exact: true })).toBeVisible()
        await expect(search).toBeEnabled()
        if (await search.getAttribute('aria-pressed') === 'true') await search.click()
        const inactiveColor = await search.evaluate((element) => getComputedStyle(element).color)
        await search.click()
        await expect(search).toHaveAttribute('aria-pressed', 'true')
        await search.hover()
        await expect(search).not.toHaveCSS('color', inactiveColor)
        await page.reload()
        await expect(search).toBeEnabled()
        await expect(search).toHaveAttribute('aria-pressed', 'true')
        await expect(page.getByText('Legacy imported content', { exact: true })).toBeVisible()
        await expect.poll(() => page.locator('body').evaluate((body) => body.scrollWidth <= innerWidth)).toBe(true)
        expect(chatPosts).toBe(0)
        await page.screenshot({ path: testInfo.outputPath(`playground-archive-${width}-${theme}.png`), fullPage: true })
      } finally {
        for (const id of channelIds) {
          await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
        }
      }
    })

    test(`navigation and saved sidebar policies remain usable at ${width}px in ${theme}`, async ({ page }, testInfo) => {
      test.setTimeout(120_000)
      await page.setViewportSize({ width, height: 1000 })
      await loginAsRoot(page)
      const options = await apiRequest<SavedOption[]>(page, '/api/option/')
      const original = options.data?.find((option) => option.key === 'SidebarModulesAdmin')?.value ?? ''
      try {
        await apiRequest(page, '/api/option/', {
          method: 'PUT',
          data: {
            key: 'SidebarModulesAdmin',
            value: JSON.stringify({
              chat: { enabled: false, playground: true, chat: false },
              console: { enabled: true, 'service-status': false, midjourney: true, task: true },
            }),
          },
        })
        await page.addInitScript((selectedTheme) => {
          localStorage.setItem('newapi:theme:v1:mode', selectedTheme)
        }, theme)
        await page.evaluate(() => localStorage.removeItem('status'))
        await page.goto('/dashboard/overview')
        const sidebar = page.locator('[data-slot="sidebar-content"]:visible')
        const openSidebar = async () => {
          if (width === 375) {
            await page.getByRole('button', { name: 'Toggle Sidebar', exact: true }).first().click()
          }
          await expect(sidebar).toBeVisible()
        }
        await openSidebar()
        await expect(sidebar.getByRole('link', { name: 'Access configuration', exact: true })).toHaveCount(0)
        const general = sidebar.locator('[data-slot="sidebar-group"]').filter({
          has: page.locator('[data-slot="sidebar-group-label"]').filter({ hasText: /^General$/ }),
        })
        const playground = general.getByRole('link', { name: 'Playground', exact: true })
        await expect(playground).toBeVisible()
        await expect(sidebar.getByRole('link', { name: 'Official status', exact: true })).toHaveCount(0)
        await playground.focus()
        await page.keyboard.press('Enter')
        await expect(page).toHaveURL(/\/playground\/?$/)
        const composerForm = page.locator('form').filter({ has: page.getByPlaceholder('Ask anything', { exact: true }) })
        await expect(composerForm.getByRole('button', { name: 'Search', exact: true })).toBeVisible()

        await page.goto('/system-settings/site/sidebar-modules')
        await expect(page.getByRole('switch', { name: 'Playground', exact: true })).toBeChecked()
        await expect(page.getByRole('switch', { name: 'Chat', exact: true })).toHaveCount(0)
        const serviceToggle = page.getByRole('switch', { name: 'Service status', exact: true })
        const officialToggle = page.getByRole('switch', { name: 'Official status', exact: true })
        const fingerprintToggle = page.getByRole('switch', { name: 'Channel fingerprint', exact: true })
        await expect(serviceToggle).not.toBeChecked()
        await expect(officialToggle).toBeChecked()
        await expect(fingerprintToggle).toBeChecked()
        await expect(officialToggle).toBeDisabled()
        await serviceToggle.click()
        await saveSidebarModules(page)
        await page.reload()
        await expect(serviceToggle).toBeChecked()
        await expect(officialToggle).toBeChecked()
        await expect(fingerprintToggle).toBeChecked()
        const stored = await apiRequest<SavedOption[]>(page, '/api/option/')
        const modules = JSON.parse(stored.data?.find((option) => option.key === 'SidebarModulesAdmin')?.value ?? '{}')
        expect(modules.chat).toEqual({ enabled: false, chat: false })
        expect(modules['service-status']).toEqual({ enabled: true, official: true, fingerprint: true })
        // Unrelated settings saves must not revive the retired direct route.
        await page.goto('/access')
        await expect(page).toHaveURL(/\/dashboard(?:\/overview)?\/?$/)
        await openSidebar()
        const status = sidebar.locator('[data-slot="sidebar-group"]').filter({
          has: page.locator('[data-slot="sidebar-group-label"]').filter({ hasText: /^Service status$/ }),
        })
        const officialLink = status.getByRole('link', { name: 'Official status', exact: true })
        const fingerprintLink = status.getByRole('link', { name: 'Channel fingerprint', exact: true })
        await expect(officialLink).toBeVisible()
        await expect(fingerprintLink).toBeVisible()
        await expect(status.getByRole('button', { name: 'Service status', exact: true })).toHaveCount(0)
        await page.screenshot({ path: testInfo.outputPath(`navigation-${width}-${theme}.png`), fullPage: true })
        await officialLink.focus()
        await page.keyboard.press('Enter')
        await expect(page).toHaveURL(/\/service-status\/?$/)
        await expect(page.getByRole('heading', { name: 'Official status', exact: true })).toBeVisible()
        await openSidebar()
        await officialLink.focus()
        await page.keyboard.press('Tab')
        await expect(fingerprintLink).toBeFocused()
        await page.keyboard.press('Enter')
        await expect(page).toHaveURL(/\/service-status\/fingerprint\/?$/)
        await expect(page.getByRole('heading', { name: 'Channel fingerprint', exact: true })).toBeVisible()

        // A new explicit false is different from an old missing child. After
        // section off/on it must stay false while the other child stays on.
        await page.goto('/system-settings/site/sidebar-modules')
        await officialToggle.click()
        await serviceToggle.click()
        await saveSidebarModules(page)
        await page.reload()
        await expect(serviceToggle).not.toBeChecked()
        await expect(officialToggle).not.toBeChecked()
        await expect(fingerprintToggle).toBeChecked()
        await serviceToggle.click()
        await saveSidebarModules(page)
        await page.reload()
        await expect(serviceToggle).toBeChecked()
        await expect(officialToggle).not.toBeChecked()
        await expect(fingerprintToggle).toBeChecked()
        await page.goto('/access')
        await expect(page).toHaveURL(/\/dashboard(?:\/overview)?\/?$/)
        await openSidebar()
        await expect(sidebar.getByRole('link', { name: 'Official status', exact: true })).toHaveCount(0)
        await expect(sidebar.getByRole('link', { name: 'Channel fingerprint', exact: true })).toBeVisible()
        await expect(sidebar.getByRole('link', { name: 'Playground', exact: true })).toBeVisible()
      } finally {
        await apiRequest(page, '/api/option/', { method: 'PUT', data: { key: 'SidebarModulesAdmin', value: original } })
      }
    })
  }
}
