import { randomUUID } from 'node:crypto'
import { createServer } from 'node:http'
import { readFile } from 'node:fs/promises'

import { expect, test } from '@playwright/test'
import type { Download, Locator, Page } from '@playwright/test'

import { readZip } from '../../../web/src/features/playground/lib/conversation/zip'
import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type ArchiveManifest = {
  format: string
  version: number
  exportedAt: string
  configurationScope: string
  projects: { id: string; name: string; createdAt: number; updatedAt: number }[]
  sessions: { id: string; file: string }[]
}

type ArchiveSession = {
  id: string
  title: string
  projectId?: string
  createdAt: number
  updatedAt: number
  messages: { key: string; from: string; versions: { id: string; content: string }[] }[]
  model: string
  parameters: Record<string, unknown>
  parameterEnabled: Record<string, boolean>
}

async function readArchive(download: Download): Promise<{
  manifest: ArchiveManifest
  sessions: ArchiveSession[]
  memberNames: string[]
}> {
  const path = await download.path()
  if (!path) throw new Error('ZIP download has no path')
  const members = await readZip(await readFile(path))
  const byName = new Map(members.map((member) => [member.name, member.data]))
  const manifestBytes = byName.get('manifest.json')
  if (!manifestBytes) throw new Error('ZIP manifest is missing')
  const decoder = new TextDecoder()
  const manifest = JSON.parse(decoder.decode(manifestBytes)) as ArchiveManifest
  const sessions = manifest.sessions.map((entry) => {
    const data = byName.get(entry.file)
    if (!data) throw new Error(`ZIP session is missing: ${entry.file}`)
    return JSON.parse(decoder.decode(data)) as ArchiveSession
  })
  return { manifest, sessions, memberNames: members.map((member) => member.name) }
}

async function getOwnerId(page: Page): Promise<number> {
  const self = await apiRequest<{ id: number }>(page, '/api/user/self')
  if (!self.data?.id) throw new Error('The signed-in account is required')
  return self.data.id
}

async function createChannel(
  page: Page,
  prefix: string,
  models: string[],
  baseUrl = 'http://127.0.0.1:1'
): Promise<number> {
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'single',
      channel: {
        name: `${prefix}-channel`,
        type: 1,
        status: 1,
        key: `sk-${prefix}`,
        models: models.join(','),
        group: 'default',
        base_url: baseUrl,
        setting: JSON.stringify({ supported_endpoints: ['chat'], no_health_probes: true }),
      },
    },
  })
  const id = created.data?.ids?.[0]
  if (!id) throw new Error('The real channel fixture was not created')
  return id
}

async function openHistory(page: Page, width: number): Promise<Locator> {
  const panel = width === 375
    ? page.getByRole('dialog', { name: 'Chat history', exact: true })
    : page.locator('aside').filter({ has: page.getByRole('heading', { name: 'Chats', exact: true }) })
  if (width === 375) {
    await page.getByRole('button', { name: 'Open chat list', exact: true }).click()
  }
  await expect(panel).toBeVisible()
  return panel
}

for (const width of [1440, 375]) {
  test(`Playground search intent and citations reach the visible reply at ${width}px`, async ({ page }) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 844 })
    let receivedBody: Record<string, unknown> | undefined
    const provider = createServer((request, response) => {
      const chunks: Buffer[] = []
      request.on('data', (chunk: Buffer) => chunks.push(chunk))
      request.on('end', () => {
        if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
          response.writeHead(404).end()
          return
        }
        receivedBody = JSON.parse(Buffer.concat(chunks).toString('utf8')) as Record<string, unknown>
        response.writeHead(200, { 'Content-Type': 'application/json' })
        response.end(JSON.stringify({
          id: 'playground-search-citation',
          object: 'chat.completion',
          created: 1_780_000_000,
          model: 'gpt-4o-mini',
          choices: [{
            index: 0,
            message: {
              role: 'assistant',
              content: 'Search result from the fixture',
              annotations: [{
                type: 'url_citation',
                url: 'https://example.com/playground-search',
                title: 'Playground search source',
              }],
            },
            finish_reason: 'stop',
          }],
          usage: { prompt_tokens: 12, completion_tokens: 5, total_tokens: 17 },
        }))
      })
    })
    await new Promise<void>((resolve, reject) => {
      provider.once('error', reject)
      provider.listen(0, '127.0.0.1', resolve)
    })
    let channelId: number | undefined
    try {
      const address = provider.address()
      if (!address || typeof address === 'string') throw new Error('Search fixture requires a loopback port')
      await loginAsRoot(page)
      const prefix = `pg-search-${randomUUID().slice(0, 8)}`
      channelId = await createChannel(page, prefix, ['gpt-4o-mini'], `http://127.0.0.1:${address.port}`)
      const ownerId = await getOwnerId(page)
      await page.evaluate((userId) => {
        localStorage.setItem(`playground_config:${userId}`, JSON.stringify({
          version: 1,
          data: { group: 'default', model: 'gpt-4o-mini', stream: false, web_search: false },
        }))
      }, ownerId)
      await page.goto('/playground')
      const composer = page.getByPlaceholder('Ask anything', { exact: true })
      const form = page.locator('form').filter({ has: composer })
      const selector = page.locator('button[role="combobox"]:visible')
      await selector.click()
      const panel = width === 375
        ? page.getByRole('dialog', { name: 'Select Model', exact: true })
        : page.locator('[data-slot="popover-content"]:visible')
      await panel.getByRole('button', { name: 'Channels', exact: true }).click()
      await panel.getByRole('textbox', { name: 'Search channels', exact: true }).fill(prefix)
      await panel.getByRole('button', { name: `${prefix}-channel`, exact: true }).click()
      await expect(panel.getByRole('option', { name: 'gpt-4o-mini', exact: true })).toBeVisible()
      await panel.getByRole('option', { name: 'gpt-4o-mini', exact: true }).click()
      await expect(panel).not.toBeVisible()

      const search = form.getByRole('button', { name: 'Search', exact: true })
      await search.click()
      await expect(search).toHaveAttribute('aria-pressed', 'true')
      await composer.fill('Find a source for this fact')
      const send = form.locator('button[type="submit"]:visible')
      await expect(send).toBeEnabled()
      await send.click()
      await expect(page.getByText('Search result from the fixture', { exact: true })).toBeVisible()
      expect(receivedBody).toMatchObject({
        model: 'gpt-4o-mini',
        web_search_options: { search_context_size: 'medium' },
      })
      const sources = page.getByRole('button', { name: 'Used 1 sources', exact: true })
      await sources.click()
      const citation = page.getByRole('link', { name: 'Playground search source', exact: true })
      await expect(citation).toBeVisible()
      await expect(citation).toHaveAttribute('href', 'https://example.com/playground-search')
      expect(receivedBody).not.toHaveProperty('tools')
    } finally {
      try {
        if (channelId) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
      } finally {
        await new Promise<void>((resolve, reject) => provider.close((error) => error ? reject(error) : resolve()))
      }
    }
  })

  test(`Playground model selector loads and scrolls the complete catalog at ${width}px`, async ({ page }) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 844 })
    await loginAsRoot(page)
    const prefix = `pg-model-${randomUUID().slice(0, 8)}`
    const models = Array.from({ length: 80 }, (_, index) =>
      `${prefix}-${String(index).padStart(3, '0')}`
    )
    const channelId = await createChannel(page, prefix, models)
    try {
      const ownerId = await getOwnerId(page)
      await page.evaluate(({ userId, model }) => {
        localStorage.setItem(`playground_config:${userId}`, JSON.stringify({
          version: 1,
          data: { group: 'default', model, stream: false },
        }))
      }, { userId: ownerId, model: models[0] })
      await page.goto('/playground')
      const trigger = page.locator('button[role="combobox"]:visible')
      await expect(trigger).toHaveCount(1)
      await expect(trigger).toBeEnabled()
      await trigger.click()
      const panel = width === 375
        ? page.getByRole('dialog', { name: 'Select Model', exact: true })
        : page.locator('[data-slot="popover-content"]:visible')
      const search = panel.getByPlaceholder('Search models...', { exact: true })
      await search.fill(prefix)
      await expect(panel.getByRole('option')).toHaveCount(models.length)
      const list = panel.locator('[data-slot="command-list"]')
      await expect.poll(() => list.evaluate((element) =>
        element.scrollHeight > element.clientHeight
      )).toBe(true)
      await expect.poll(() => panel.evaluate((element) => {
        const bounds = element.getBoundingClientRect()
        return bounds.top >= 0 && bounds.bottom <= innerHeight &&
          bounds.left >= 0 && bounds.right <= innerWidth
      })).toBe(true)
      const bounds = await list.evaluate((element) => element.getBoundingClientRect().toJSON())
      expect(bounds.top).toBeGreaterThanOrEqual(0)
      expect(bounds.bottom).toBeLessThanOrEqual(844)
      const lastModel = models[models.length - 1]
      const last = panel.getByRole('option', { name: lastModel, exact: true })
      await last.scrollIntoViewIfNeeded()
      await expect.poll(() => list.evaluate((element) => element.scrollTop)).toBeGreaterThan(0)
      await expect(last).toBeInViewport()
      await last.click()
      await expect(panel).not.toBeVisible()
      await expect(trigger).toContainText(lastModel)
      await trigger.click()
      await panel.getByRole('button', { name: 'Channels', exact: true }).click()
      await panel.getByRole('textbox', { name: 'Search channels', exact: true }).fill(prefix)
      const channel = panel.getByRole('button', { name: `${prefix}-channel`, exact: true })
      await expect(channel).toBeVisible()
      await channel.click()
      await expect(panel.getByRole('option')).toHaveCount(models.length)
      await expect(trigger).toHaveAttribute('title', `${prefix}-channel`)
      await expect(trigger).toContainText(lastModel)
      await search.fill(lastModel)
      await expect(panel.getByRole('option')).toHaveCount(1)
      await expect(panel.getByRole('option', { name: lastModel, exact: true })).toBeVisible()
    } finally {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
  })

  test(`Playground ZIP exports preserve selected and project boundaries at ${width}px`, async ({ page }) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 844 })
    await loginAsRoot(page)
    const prefix = `pg-zip-${randomUUID().slice(0, 8)}`
    const projectId = `${prefix}-project`
    const projectTitles = [`${prefix}-project-a`, `${prefix}-project-b`]
    const ungroupedTitle = `${prefix}-ungrouped`
    const legacy = {
      version: 1,
      exportedAt: '2026-12-17T00:00:00.000Z',
      configurationScope: 'playground',
      sessions: [
        ...projectTitles.map((title, index) => ({
          id: `${prefix}-source-${index}`,
          title,
          projectId,
          ...(index === 1 ? { archived: true } : {}),
          createdAt: 1_700_000_000_000 + index,
          updatedAt: 1_700_000_000_100 + index,
          messages: [{
            key: `${title}-message`,
            from: 'user',
            versions: [{ id: `${title}-version`, content: `${title} content` }],
          }],
          model: 'zip-model',
          parameters: { group: 'default', temperature: 0, stream: false },
          parameterEnabled: { temperature: false },
        })),
        {
          id: `${prefix}-ungrouped-source`,
          title: ungroupedTitle,
          createdAt: 1_700_000_000_200,
          updatedAt: 1_700_000_000_300,
          messages: [{
            key: `${ungroupedTitle}-message`,
            from: 'user',
            versions: [{ id: `${ungroupedTitle}-version`, content: `${ungroupedTitle} content` }],
          }],
          model: 'zip-model',
          parameters: { group: 'default', temperature: 0, stream: false },
          parameterEnabled: { temperature: false },
        },
      ],
    }
    const ownerId = await getOwnerId(page)
    await page.goto('/playground')
    const panel = await openHistory(page, width)
    await panel.locator('input[type="file"]').setInputFiles({
      name: `${prefix}.json`,
      mimeType: 'application/json',
      buffer: Buffer.from(JSON.stringify(legacy)),
    })
    await expect(panel.getByText(projectTitles[0], { exact: true })).toBeVisible()
    await expect(panel.getByText(ungroupedTitle, { exact: true })).toBeVisible()
    const saved = await page.evaluate((userId) => {
      const raw = localStorage.getItem(`playground_conversations:${userId}`)
      if (!raw) throw new Error('Imported conversations were not persisted')
      return JSON.parse(raw).data as {
        conversations: { id: string; title: string; projectId?: string }[]
        projects: { id: string; name: string }[]
      }
    }, ownerId)
    const importedProject = saved.projects.find((project) => project.name === projectId)
    if (!importedProject) throw new Error('The imported project was not created')
    const projectChats = saved.conversations.filter((item) => projectTitles.includes(item.title))
    expect(projectChats).toHaveLength(2)
    expect(projectChats.map((item) => item.projectId))
      .toEqual([importedProject.id, importedProject.id])
    const activeIdBefore = await page.evaluate((userId) => {
      const raw = localStorage.getItem(`playground_conversations:${userId}`)
      if (!raw) throw new Error('Conversation index is unavailable')
      return JSON.parse(raw).data.activeId as string | null
    }, ownerId)

    const selected = panel.getByRole('checkbox', { name: `Select chat: ${projectTitles[0]}`, exact: true })
    const ungroupedSelection = panel.getByRole('checkbox', { name: `Select chat: ${ungroupedTitle}`, exact: true })
    await selected.check()
    await ungroupedSelection.check()
    const selectedDownload = page.waitForEvent('download')
    await panel.getByRole('button', { name: 'Export selected chats', exact: true }).click()
    const download = await selectedDownload
    expect(download.suggestedFilename()).toMatch(/\.zip$/)
    const selectedArchive = await readArchive(download)
    expect(selectedArchive.manifest.format).toBe('new-api-playground')
    expect(new Date(selectedArchive.manifest.exportedAt).toISOString())
      .toBe(selectedArchive.manifest.exportedAt)
    expect(selectedArchive.manifest.version).toBe(2)
    expect(selectedArchive.manifest.configurationScope).toBe('playground')
    expect(selectedArchive.manifest.projects.map((project) => project.id)).toEqual([importedProject.id])
    expect(selectedArchive.sessions.map((session) => session.title)).toEqual([
      projectTitles[0], ungroupedTitle,
    ])
    expect(selectedArchive.sessions[1]).not.toHaveProperty('projectId')
    expect(selectedArchive.sessions[0]).toMatchObject({
      projectId: importedProject.id,
      model: 'zip-model',
      parameters: { group: 'default', temperature: 0, stream: false },
      parameterEnabled: { temperature: false },
      messages: [{ versions: [{ content: `${projectTitles[0]} content` }] }],
      createdAt: 1_700_000_000_000,
      updatedAt: 1_700_000_000_100,
    })
    expect(selectedArchive.memberNames).toEqual([
      'manifest.json', 'conversation-000001.json', 'conversation-000002.json',
    ])
    expect(selectedArchive.sessions.some((session) => session.title === projectTitles[1])).toBe(false)
    expect(selectedArchive.manifest.sessions.map((session) => session.id))
      .toEqual(selectedArchive.sessions.map((session) => session.id))

    const projectHeader = panel.getByRole('button', {
      name: new RegExp(`^${importedProject.name}\\s*1$`),
    })
    const projectMenu = projectHeader
      .locator('xpath=..')
      .getByRole('button', { name: 'More options', exact: true })
    await projectMenu.click()
    const projectDownload = page.waitForEvent('download')
    await page.getByRole('menuitem', { name: 'Export project', exact: true }).click()
    const downloadedProject = await projectDownload
    expect(downloadedProject.suggestedFilename()).toMatch(/\.zip$/)
    const projectArchive = await readArchive(downloadedProject)
    expect(projectArchive.manifest.projects.map((item) => item.id)).toEqual([importedProject.id])
    expect(new Set(projectArchive.sessions.map((session) => session.title))).toEqual(
      new Set(projectTitles)
    )
    expect(projectArchive.sessions).toHaveLength(projectTitles.length)
    expect(projectArchive.sessions.every((session) => session.projectId === importedProject.id)).toBe(true)
    expect(projectArchive.sessions.some((session) => session.title === ungroupedTitle)).toBe(false)
    expect(projectArchive.sessions.every((session) =>
      session.messages[0]?.versions[0]?.content === `${session.title} content`
    )).toBe(true)
    for (const session of projectArchive.sessions) {
      const source = legacy.sessions.find((item) => item.title === session.title)
      if (!source) throw new Error('An unselected session was exported')
      expect(session).toMatchObject({
        model: source.model,
        parameters: source.parameters,
        parameterEnabled: source.parameterEnabled,
        createdAt: source.createdAt,
        updatedAt: source.updatedAt,
      })
      expect(session.id).not.toBe(source.id)
    }
    await expect(selected).toBeChecked()
    await expect(ungroupedSelection).toBeChecked()
    const activeIdAfter = await page.evaluate((userId) => {
      const raw = localStorage.getItem(`playground_conversations:${userId}`)
      if (!raw) throw new Error('Conversation index is unavailable')
      return JSON.parse(raw).data.activeId as string | null
    }, ownerId)
    expect(activeIdAfter).toBe(activeIdBefore)
    expect(projectArchive.memberNames).toEqual([
      'manifest.json',
      'conversation-000001.json',
      'conversation-000002.json',
    ])
  })
}
