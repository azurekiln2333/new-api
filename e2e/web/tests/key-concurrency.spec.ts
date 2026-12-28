import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type KeyCapacity = {
  id: string
  rev: number
  index: number
  max_concurrent_requests: number | null
}

for (const width of [1440, 390]) {
  test(`an overdue concurrency sample stays digits-only in blue-violet at ${width}px`, async ({
    page,
  }, testInfo) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const name = `r41-stale-${randomUUID().slice(0, 8)}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name,
          type: 1,
          key: 'r41-fictional-concurrency-key',
          models: 'r41-model',
          group: 'default',
          status: 1,
          setting: JSON.stringify({ max_concurrent_requests: 10 }),
        },
      },
    })
    const id = created.data?.ids[0]
    if (!id) throw new Error('The R41 concurrency channel was not created')
    let delayRefresh = false
    let refreshStarted = false
    let failRefresh = false
    let releaseRefresh!: () => void
    const refreshGate = new Promise<void>((resolve) => {
      releaseRefresh = resolve
    })
    try {
      await page.addInitScript(() => {
        localStorage.setItem('channels:view-mode', 'card')
        localStorage.setItem('channel-status-filter', 'all')
      })
      await page.clock.install()
      // The first count and all channel data come from the real gateway. Only
      // the transport of later refreshes is delayed, then failed, deterministically.
      await page.route('**/api/channel/concurrency?*', async (route) => {
        if (!delayRefresh) {
          await route.continue()
          return
        }
        refreshStarted = true
        await refreshGate
        if (failRefresh) {
          await route.fulfill({
            status: 403,
            contentType: 'application/json',
            body: JSON.stringify({
              success: false,
              message: 'R41 refresh fixture failed',
            }),
          })
          return
        }
        await route.continue()
      })
      await page.goto(`/channels/?filter=${name}`)
      const card = page.locator(`[data-sortable-id="channel:${id}"]`)
      const fresh = card.getByText('0/10', { exact: true })
      await expect(fresh).toBeVisible()
      const freshColour = await fresh.evaluate(
        (element) => getComputedStyle(element).color
      )
      await page.screenshot({
        path: testInfo.outputPath(`fresh-concurrency-card-${width}.png`),
        fullPage: true,
      })
      await page.clock.pauseAt(new Date(Date.now() + 1000))
      delayRefresh = true
      await page.clock.runFor(5000)
      await expect.poll(() => refreshStarted).toBe(true)
      await page.clock.runFor(10_000)
      await expect(card.getByText('Stale', { exact: true })).toHaveCount(0)
      await expect(
        card.getByText('Refresh failed', { exact: true })
      ).toHaveCount(0)
      await expect(card.getByText('Unavailable', { exact: true })).toHaveCount(
        0
      )
      // R60: the digits stay, turn blue-violet, and the reason lives only in the
      // accessible name and tooltip.
      const reading = card.getByLabel('Concurrency: 0/10: Stale', {
        exact: true,
      })
      await expect(reading).toHaveText('0/10')
      await expect
        .poll(() =>
          reading.evaluate((element) => getComputedStyle(element).color)
        )
        .not.toBe(freshColour)
      await page.clock.resume()
      await reading.hover()
      const tooltip = page
        .locator('[data-slot="tooltip-content"]')
        .filter({ hasText: 'Current requests: 0' })
      await expect(tooltip).toContainText('Stale')
      await page.mouse.move(0, 0)
      await expect(tooltip).toHaveCount(0)
      await page.screenshot({
        path: testInfo.outputPath(`stale-concurrency-card-${width}.png`),
        fullPage: true,
      })
      await card.getByRole('button', { name, exact: true }).click()
      const drawer = page.getByRole('dialog', { name, exact: true })
      const summary = drawer.getByRole('region', {
        name: 'Concurrency',
        exact: true,
      })
      const current = summary.getByLabel('0 / 10: Stale', { exact: true })
      await expect(current).toHaveText('0 / 10')
      await expect(current).toHaveAttribute('title', 'Stale')
      await expect(summary.getByText('Stale', { exact: true })).toHaveCount(0)
      await expect
        .poll(() =>
          summary.evaluate(
            (element) => element.scrollWidth <= element.clientWidth + 1
          )
        )
        .toBe(true)
      await page.screenshot({
        path: testInfo.outputPath(`stale-concurrency-drawer-${width}.png`),
        fullPage: true,
      })
      failRefresh = true
      releaseRefresh()
      await expect(
        summary.getByText('Last known sample; the latest refresh failed', {
          exact: true,
        })
      ).toBeVisible()
      await expect(current).toHaveText('0 / 10')
      await drawer.getByRole('button', { name: 'Close', exact: true }).click()
      await expect(drawer).toHaveCount(0)
      // R60: a failed refresh never adds an inline Refresh-failed text label to
      // the card; the digits simply keep their blue-violet colour.
      await expect(
        card.getByText('Refresh failed', { exact: true })
      ).toHaveCount(0)
      await expect(card.getByText('Stale', { exact: true })).toHaveCount(0)
      await expect(card.getByText('0/10', { exact: true })).toBeVisible()
    } finally {
      releaseRefresh()
      await page.unroute('**/api/channel/concurrency?*')
      await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
    }
  })

  test(`a never-read channel with a cap shows an en-dash numerator in blue-violet at ${width}px`, async ({
    page,
  }, testInfo) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const name = `r60-never-${randomUUID().slice(0, 8)}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name,
          type: 1,
          key: 'r60-never-read-key',
          models: 'r60-model',
          group: 'default',
          status: 1,
          setting: JSON.stringify({ max_concurrent_requests: 10 }),
        },
      },
    })
    const id = created.data?.ids[0]
    if (!id) throw new Error('The R60 never-read channel was not created')
    try {
      await page.addInitScript(() => {
        localStorage.setItem('channels:view-mode', 'card')
        localStorage.setItem('channel-status-filter', 'all')
      })
      // Every concurrency sample answers an unread numerator against the known
      // cap, deterministically.
      await page.route('**/api/channel/concurrency?*', async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            success: true,
            data: {
              items: [
                {
                  id,
                  current: null,
                  limit: 10,
                  scope: 'instance',
                  sample_time: Date.now(),
                },
              ],
            },
          }),
        })
      })
      await page.goto(`/channels/?filter=${name}`)
      const card = page.locator(`[data-sortable-id="channel:${id}"]`)
      // R60: a capped but never-read channel shows –/10 in blue-violet, never an
      // Unavailable text badge or an invented zero.
      const digits = card.getByText('–/10', { exact: true })
      await expect(digits).toBeVisible()
      await expect(card.getByText('Unavailable', { exact: true })).toHaveCount(
        0
      )
      await expect(card.getByText('0/10', { exact: true })).toHaveCount(0)
      const colour = await digits.evaluate(
        (element) =>
          getComputedStyle(
            element.closest('[data-slot="tooltip-trigger"]') as Element
          ).color
      )
      expect(colour).not.toBe('rgba(0, 0, 0, 0)')
      await page.screenshot({
        path: testInfo.outputPath(`never-read-concurrency-card-${width}.png`),
        fullPage: true,
      })
    } finally {
      await page.unroute('**/api/channel/concurrency?*')
      await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
    }
  })

  test(`an unlimited channel shows its live count against ∞ at ${width}px`, async ({
    page,
  }, testInfo) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const name = `r60-unlimited-${randomUUID().slice(0, 8)}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name,
          type: 1,
          key: 'r60-unlimited-key',
          models: 'r60-model',
          group: 'default',
          status: 1,
        },
      },
    })
    const id = created.data?.ids[0]
    if (!id) throw new Error('The R60 unlimited channel was not created')
    try {
      await page.addInitScript(() => {
        localStorage.setItem('channels:view-mode', 'card')
        localStorage.setItem('channel-status-filter', 'all')
      })
      await page.route('**/api/channel/concurrency?*', async (route) => {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            success: true,
            data: {
              items: [
                {
                  id,
                  current: 3,
                  limit: null,
                  scope: 'instance',
                  sample_time: Date.now(),
                },
              ],
            },
          }),
        })
      })
      await page.goto(`/channels/?filter=${name}`)
      const card = page.locator(`[data-sortable-id="channel:${id}"]`)
      // R60: an unlimited channel shows current/∞, never a fabricated cap.
      await expect(card.getByText('3 / ∞', { exact: true })).toBeVisible()
      await page.screenshot({
        path: testInfo.outputPath(`unlimited-concurrency-card-${width}.png`),
        fullPage: true,
      })
    } finally {
      await page.unroute('**/api/channel/concurrency?*')
      await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
    }
  })
}

test('Key concurrency saves independent limits and restores inherited capacity after reload', async ({
  page,
}) => {
  await loginAsRoot(page)
  const channelName = `e2e-key-concurrency-${Date.now()}`
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'multi_to_single',
      multi_key_mode: 'random',
      channel: {
        name: channelName,
        type: 1,
        key: 'e2e-concurrency-first\ne2e-concurrency-second',
        models: 'gpt-6-astra',
        group: 'default',
        status: 1,
      },
    },
  })
  const channelId = created.data?.ids[0]
  expect(channelId).toBeGreaterThan(0)
  const initial = await apiRequest<{ keys: KeyCapacity[] }>(
    page,
    '/api/channel/multi_key/manage',
    {
      method: 'POST',
      data: { channel_id: channelId, action: 'get_key_status' },
    }
  )
  const selected = initial.data?.keys.find((key) => key.index === 1)
  const sibling = initial.data?.keys.find((key) => key.index === 0)
  if (!selected || !sibling)
    throw new Error('The fixture needs two stable Keys')
  expect(selected.max_concurrent_requests).toBeNull()
  await page.addInitScript(() => {
    window.localStorage.setItem('channels:view-mode', 'table')
  })
  await page.goto('/channels')
  await page.getByPlaceholder('Filter by name, ID, or key...').fill(channelName)
  const channelRow = page.getByRole('row').filter({ hasText: channelName })
  const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
  const keyRow = manager.getByRole('row').filter({
    has: page.getByRole('cell', { name: selected.id, exact: true }),
  })
  const editor = page.getByRole('dialog', { name: 'Edit Key', exact: true })
  const inherit = editor.getByRole('switch', {
    name: 'Inherit channel concurrency',
    exact: true,
  })
  const input = editor.getByRole('textbox', {
    name: 'Concurrency limit',
    exact: true,
  })
  await channelRow
    .getByRole('button', { name: 'Open menu', exact: true })
    .click()
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
  await expect(inherit).toBeChecked()
  await inherit.click()
  await input.fill('3')
  await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(editor).toHaveCount(0)

  for (const limit of [3, 0, null]) {
    await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    if (limit === 3) await expect(inherit).toBeChecked()
    if (limit === 3 || limit === null) await inherit.click()
    if (limit !== null) {
      await input.fill(String(limit))
    }
    const saveResponse = page.waitForResponse((response) => {
      if (
        new URL(response.url()).pathname !== '/api/channel/multi_key/manage' ||
        response.request().method() !== 'POST'
      )
        return false
      return (
        response.request().postDataJSON().action === 'set_key_configuration'
      )
    })
    await editor.getByRole('button', { name: 'Save', exact: true }).click()
    const saved = await saveResponse
    expect(saved.ok()).toBe(true)
    expect(saved.request().postDataJSON()).toMatchObject({
      channel_id: channelId,
      action: 'set_key_configuration',
      key_entry_id: selected.id,
      expected_rev: selected.rev,
      max_concurrent_requests: limit,
    })
    expect(((await saved.json()) as { success: boolean }).success).toBe(true)
    selected.rev++
    await expect(editor).toHaveCount(0)
    await page.reload()
    await channelRow
      .getByRole('button', { name: 'Open menu', exact: true })
      .click()
    await page
      .getByRole('menuitem', { name: 'Manage Keys', exact: true })
      .click()
    await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    await expect(inherit).toHaveAttribute(
      'aria-checked',
      String(limit === null)
    )
    if (limit !== null) await expect(input).toHaveValue(String(limit))
    await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(editor).toHaveCount(0)
    const current = await apiRequest<{ keys: KeyCapacity[] }>(
      page,
      '/api/channel/multi_key/manage',
      {
        method: 'POST',
        data: { channel_id: channelId, action: 'get_key_status' },
      }
    )
    expect(
      current.data?.keys.find((key) => key.id === selected.id)
    ).toMatchObject({
      rev: selected.rev,
      max_concurrent_requests: limit,
    })
    expect(
      current.data?.keys.find((key) => key.id === sibling.id)
    ).toMatchObject({
      rev: sibling.rev,
      max_concurrent_requests: null,
    })
  }
})

for (const type of [1, 57]) {
  test(`single-Key provider ${type} exposes its saved concurrency policy through channel actions`, async ({
    page,
  }) => {
    await loginAsRoot(page)
    const channelName = `e2e-single-concurrency-${type}-${Date.now()}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: channelName,
          type,
          key:
            type === 57
              ? JSON.stringify({
                  access_token: 'e2e-concurrency-token',
                  account_id: 'e2e-concurrency-account',
                })
              : 'e2e-single-concurrency-key',
          models: 'gpt-6-astra',
          group: 'default',
          status: 1,
        },
      },
    })
    const channelId = created.data?.ids[0]
    if (!channelId) throw new Error('The single-Key channel was not created')
    try {
      const initial = await apiRequest<{ keys: KeyCapacity[] }>(
        page,
        '/api/channel/multi_key/manage',
        {
          method: 'POST',
          data: { channel_id: channelId, action: 'get_key_status' },
        }
      )
      expect(initial.data?.keys).toHaveLength(1)
      const selected = initial.data?.keys[0]
      if (!selected) throw new Error('The fixture needs one saved allocation')
      expect(selected.max_concurrent_requests).toBeNull()
      await page.addInitScript(() => {
        window.localStorage.setItem('channels:view-mode', 'table')
      })
      await page.goto('/channels')
      await page
        .getByPlaceholder('Filter by name, ID, or key...')
        .fill(channelName)
      const channelRow = page.getByRole('row').filter({ hasText: channelName })
      const manager = page.getByRole(type === 1 ? 'alertdialog' : 'dialog', {
        name: /Multi-Key Management/,
      })
      const editor = page.getByRole('dialog', { name: 'Edit Key', exact: true })
      const inherit = editor.getByRole('switch', {
        name: 'Inherit channel concurrency',
        exact: true,
      })
      const input = editor.getByRole('textbox', {
        name: 'Concurrency limit',
        exact: true,
      })
      await channelRow
        .getByRole('button', { name: 'Open menu', exact: true })
        .click()
      await page
        .getByRole('menuitem', { name: 'Manage Keys', exact: true })
        .click()
      await expect(
        manager.getByText(selected.id, { exact: true })
      ).toBeVisible()
      if (type === 57) {
        await expect(
          manager.getByRole('button', { name: 'Add key', exact: true })
        ).toHaveCount(0)
      } else {
        await expect(
          manager.getByRole('button', { name: 'Add key', exact: true })
        ).toBeVisible()
      }
      await manager
        .getByRole('button', { name: 'Key concurrency limit', exact: true })
        .click()
      await inherit.click()
      await input.fill('3')
      await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(editor).toHaveCount(0)
      const cancelled = await apiRequest<{ keys: KeyCapacity[] }>(
        page,
        '/api/channel/multi_key/manage',
        {
          method: 'POST',
          data: { channel_id: channelId, action: 'get_key_status' },
        }
      )
      expect(cancelled.data?.keys).toHaveLength(1)
      expect(cancelled.data?.keys[0]).toMatchObject({
        id: selected.id,
        rev: selected.rev,
        max_concurrent_requests: null,
      })

      for (const limit of [3, 0, null]) {
        await manager
          .getByRole('button', { name: 'Key concurrency limit', exact: true })
          .click()
        if (limit === 3 || limit === null) await inherit.click()
        if (limit !== null) await input.fill(String(limit))
        const saveResponse = page.waitForResponse((response) => {
          if (
            new URL(response.url()).pathname !==
              '/api/channel/multi_key/manage' ||
            response.request().method() !== 'POST'
          )
            return false
          return (
            response.request().postDataJSON().action === 'set_key_configuration'
          )
        })
        await editor.getByRole('button', { name: 'Save', exact: true }).click()
        const saved = await saveResponse
        expect(saved.ok()).toBe(true)
        expect(saved.request().postDataJSON()).toMatchObject({
          channel_id: channelId,
          action: 'set_key_configuration',
          key_entry_id: selected.id,
          expected_rev: selected.rev,
          max_concurrent_requests: limit,
        })
        expect(((await saved.json()) as { success: boolean }).success).toBe(
          true
        )
        selected.rev++
        await expect(editor).toHaveCount(0)
        await page.reload()
        await channelRow
          .getByRole('button', { name: 'Open menu', exact: true })
          .click()
        await page
          .getByRole('menuitem', { name: 'Manage Keys', exact: true })
          .click()
        await expect(
          manager.getByText(selected.id, { exact: true })
        ).toBeVisible()
        await manager
          .getByRole('button', { name: 'Key concurrency limit', exact: true })
          .click()
        await expect(inherit).toHaveAttribute(
          'aria-checked',
          String(limit === null)
        )
        if (limit !== null) await expect(input).toHaveValue(String(limit))
        await editor
          .getByRole('button', { name: 'Cancel', exact: true })
          .click()
        await expect(editor).toHaveCount(0)
        const current = await apiRequest<{ keys: KeyCapacity[] }>(
          page,
          '/api/channel/multi_key/manage',
          {
            method: 'POST',
            data: { channel_id: channelId, action: 'get_key_status' },
          }
        )
        expect(current.data?.keys).toHaveLength(1)
        expect(current.data?.keys[0]).toMatchObject({
          id: selected.id,
          rev: selected.rev,
          max_concurrent_requests: limit,
        })
      }
    } finally {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
  })
}

test('channel details lists every Key against its real pool on a shared-limited channel', async ({
  page,
}) => {
  await loginAsRoot(page)
  const channelName = `e2e-key-pools-${Date.now()}`
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'multi_to_single',
      multi_key_mode: 'random',
      channel: {
        name: channelName,
        type: 1,
        key: 'e2e-pool-inherited\ne2e-pool-zero\ne2e-pool-independent',
        models: 'gpt-6-astra',
        group: 'default',
        status: 1,
        setting: JSON.stringify({ max_concurrent_requests: 10 }),
      },
    },
  })
  const channelId = created.data?.ids[0]
  if (!channelId) throw new Error('The key-pool channel was not created')
  try {
    const initial = await apiRequest<{ keys: KeyCapacity[] }>(
      page,
      '/api/channel/multi_key/manage',
      {
        method: 'POST',
        data: { channel_id: channelId, action: 'get_key_status' },
      }
    )
    const keys = [...(initial.data?.keys ?? [])].sort(
      (a, b) => a.index - b.index
    )
    if (keys.length !== 3)
      throw new Error('The fixture needs three stable Keys')
    const [inherited, explicitZero, independent] = keys
    for (const [key, limit] of [
      [explicitZero, 0],
      [independent, 1],
    ] as const) {
      const result = await apiRequest<{ success: boolean }>(
        page,
        '/api/channel/multi_key/manage',
        {
          method: 'POST',
          data: {
            channel_id: channelId,
            action: 'set_key_concurrency',
            key_entry_id: key.id,
            expected_rev: key.rev,
            max_concurrent_requests: limit,
          },
        }
      )
      expect(result).toMatchObject({ success: true })
    }
    await page.addInitScript(() => {
      window.localStorage.setItem('channels:view-mode', 'card')
      window.localStorage.setItem('channel-status-filter', 'all')
    })
    await page.goto(`/channels/?filter=${channelName}`)
    const card = page.locator(`[data-sortable-id="channel:${channelId}"]`)
    await card.getByRole('button', { name: channelName, exact: true }).click()
    const drawer = page.getByRole('dialog', { name: channelName, exact: true })
    const summary = drawer.getByRole('region', {
      name: 'Concurrency',
      exact: true,
    })
    await expect(summary.locator('[data-concurrency-shared]')).toHaveText('0')
    const list = drawer.locator('[data-key-concurrency-list]')
    await expect(list.locator('[data-key-concurrency-row]')).toHaveCount(3)
    await expect(
      list.locator(`[data-key-concurrency-row="${inherited.id}"]`)
    ).toContainText('Shared pool')
    await expect(
      list.locator(
        `[data-key-concurrency-row="${inherited.id}"] [data-key-concurrency-value]`
      )
    ).toHaveText('0 / 10')
    await expect(
      list.locator(`[data-key-concurrency-row="${explicitZero.id}"]`)
    ).not.toContainText('Shared pool')
    await expect(
      list.locator(
        `[data-key-concurrency-row="${explicitZero.id}"] [data-key-concurrency-value]`
      )
    ).toHaveText('0 / ∞')
    await expect(
      list.locator(
        `[data-key-concurrency-row="${independent.id}"] [data-key-concurrency-value]`
      )
    ).toHaveText('0 / 1')
  } finally {
    await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
  }
})
