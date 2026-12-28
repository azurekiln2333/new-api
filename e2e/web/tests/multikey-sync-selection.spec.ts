import { createServer } from 'node:http'

import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SavedKey = {
  id: string
  rev: number
  index: number
  scope_mode: string
  models?: string[]
}

const inventories: Record<string, string[]> = {
  'e2e-select-key-alpha': ['alpha-one', 'alpha-two', 'shared-model'],
  'e2e-select-key-beta': ['beta-one', 'beta-two', 'shared-model'],
}

async function startProvider() {
  const provider = createServer((request, response) => {
    if (request.url !== '/v1/models') {
      response.writeHead(404).end()
      return
    }
    const credential =
      request.headers.authorization?.replace(/^Bearer /, '') ?? ''
    const models = inventories[credential]
    if (!models) {
      response.writeHead(401).end()
      return
    }
    response.writeHead(200, { 'Content-Type': 'application/json' })
    response.end(JSON.stringify({ data: models.map((id) => ({ id })) }))
  })
  await new Promise<void>((resolve, reject) => {
    provider.once('error', reject)
    provider.listen(0, '127.0.0.1', resolve)
  })
  const address = provider.address()
  if (!address || typeof address === 'string') {
    throw new Error('Provider did not start')
  }
  return { provider, port: address.port }
}

async function createChannel(page: Page, name: string, port: number) {
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'multi_to_single',
      multi_key_mode: 'random',
      channel: {
        name,
        type: 1,
        key: Object.keys(inventories).join(String.fromCharCode(10)),
        models: 'channel-one',
        base_url: `http://127.0.0.1:${port}`,
        group: 'default',
        status: 1,
      },
    },
  })
  const channelId = created.data?.ids[0]
  if (!channelId) throw new Error('Channel was not created')
  return channelId
}

async function openManager(page: Page, name: string) {
  await page.addInitScript(() => {
    window.localStorage.setItem('channels:view-mode', 'table')
  })
  await page.goto('/channels')
  await page.getByPlaceholder('Filter by name, ID, or key...').fill(name)
  const row = page.getByRole('row').filter({ hasText: name })
  await expect(row).toHaveCount(1)
  await row.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  return page.getByRole('dialog', { name: /Multi-Key Management/ })
}

async function readKeys(page: Page, channelId: number) {
  const response = await apiRequest<{ keys: SavedKey[] }>(
    page,
    '/api/channel/multi_key/manage',
    {
      method: 'POST',
      data: { channel_id: channelId, action: 'get_key_status', page_size: 100 },
    }
  )
  return response.data?.keys ?? []
}

test('per-Key and all-Key selection only change visible models, and a successful save closes the dialog', async ({
  page,
}) => {
  const { provider, port } = await startProvider()
  let channelId: number | undefined
  const channelName = `e2e-multikey-select-${Date.now()}`
  try {
    await loginAsRoot(page)
    channelId = await createChannel(page, channelName, port)
    const keys = await readKeys(page, channelId)
    expect(keys).toHaveLength(2)
    const [firstKey, secondKey] = keys

    const manager = await openManager(page, channelName)
    await manager
      .getByRole('button', { name: 'Sync models from upstream', exact: true })
      .click()
    const sync = page.getByRole('dialog', {
      name: 'Sync models from upstream',
      exact: true,
    })
    await expect(sync).toBeVisible()

    const first = sync.getByRole('group', {
      name: `Models for Key ${firstKey.id}`,
      exact: true,
    })
    const second = sync.getByRole('group', {
      name: `Models for Key ${secondKey.id}`,
      exact: true,
    })
    const search = 'Search models...'
    await expect(
      first.getByRole('checkbox', { name: 'alpha-one', exact: true })
    ).not.toBeChecked()

    // A per-Key Select all adds only the models that pass the search filter.
    await first
      .getByRole('textbox', { name: search, exact: true })
      .fill('alpha')
    await first.getByRole('button', { name: 'Select all', exact: true }).click()
    await expect(
      first.getByRole('checkbox', { name: 'alpha-one', exact: true })
    ).toBeChecked()
    await expect(
      first.getByRole('checkbox', { name: 'alpha-two', exact: true })
    ).toBeChecked()

    // Clearing under a narrower filter keeps the earlier hidden selection and
    // never touches another Key.
    await first
      .getByRole('textbox', { name: search, exact: true })
      .fill('alpha-two')
    await first.getByRole('button', { name: 'Clear', exact: true }).click()
    await first.getByRole('textbox', { name: search, exact: true }).fill('')
    await expect(
      first.getByRole('checkbox', { name: 'alpha-two', exact: true })
    ).not.toBeChecked()
    await expect(
      first.getByRole('checkbox', { name: 'alpha-one', exact: true })
    ).toBeChecked()
    await expect(
      first.getByRole('checkbox', { name: 'shared-model', exact: true })
    ).not.toBeChecked()
    await expect(
      second.getByRole('checkbox', { name: 'shared-model', exact: true })
    ).not.toBeChecked()

    // The global control reaches every Key, still limited to visible models.
    // Both filters stay narrow so only one model per Key can change.
    const toolbar = sync.getByRole('group', { name: 'All Keys', exact: true })
    await first
      .getByRole('textbox', { name: search, exact: true })
      .fill('alpha-one')
    await second
      .getByRole('textbox', { name: search, exact: true })
      .fill('beta-one')
    await toolbar
      .getByRole('button', { name: 'Select all', exact: true })
      .click()
    await expect(
      second.getByRole('checkbox', { name: 'beta-one', exact: true })
    ).toBeChecked()
    await second.getByRole('textbox', { name: search, exact: true }).fill('')
    await expect(
      second.getByRole('checkbox', { name: 'beta-two', exact: true })
    ).not.toBeChecked()
    await expect(
      second.getByRole('checkbox', { name: 'shared-model', exact: true })
    ).not.toBeChecked()
    await first.getByRole('textbox', { name: search, exact: true }).fill('')
    await expect(
      first.getByRole('checkbox', { name: 'alpha-two', exact: true })
    ).not.toBeChecked()

    // The same global control clears only what each Key still shows.
    await first
      .getByRole('textbox', { name: search, exact: true })
      .fill('alpha-one')
    await second
      .getByRole('textbox', { name: search, exact: true })
      .fill('beta-one')
    await toolbar.getByRole('button', { name: 'Clear', exact: true }).click()
    await expect(
      first.getByRole('checkbox', { name: 'alpha-one', exact: true })
    ).not.toBeChecked()
    await expect(
      second.getByRole('checkbox', { name: 'beta-one', exact: true })
    ).not.toBeChecked()
    await toolbar
      .getByRole('button', { name: 'Select all', exact: true })
      .click()
    await expect(
      first.getByRole('checkbox', { name: 'alpha-one', exact: true })
    ).toBeChecked()
    await expect(
      second.getByRole('checkbox', { name: 'beta-one', exact: true })
    ).toBeChecked()

    // Nothing is written before Apply.
    expect(await readKeys(page, channelId)).toEqual(keys)

    await sync.getByRole('button', { name: 'Apply', exact: true }).click()

    // Success closes the preview dialog on its own and returns to the manager.
    await expect(sync).toHaveCount(0)
    await expect(
      page.getByRole('dialog', { name: /Multi-Key Management/ })
    ).toBeVisible()

    const expectedByKey: Record<string, string[]> = {
      [firstKey.id]: ['alpha-one'],
      [secondKey.id]: ['beta-one'],
    }
    for (const [keyId, expected] of Object.entries(expectedByKey)) {
      await expect
        .poll(async () => {
          const current = (await readKeys(page, channelId as number)).find(
            (entry) => entry.id === keyId
          )
          return { scope: current?.scope_mode, models: current?.models }
        })
        .toEqual({ scope: 'allowlist', models: expected })
    }

    // Reopening neither restores the old dialog nor loses the saved scopes.
    await page.reload()
    await openManager(page, channelName)
    await expect(
      page.getByRole('dialog', {
        name: 'Sync models from upstream',
        exact: true,
      })
    ).toHaveCount(0)
    for (const [keyId, expected] of Object.entries(expectedByKey)) {
      const current = (await readKeys(page, channelId)).find(
        (entry) => entry.id === keyId
      )
      expect(current?.models).toEqual(expected)
    }
  } finally {
    if (channelId) {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
    // The gateway may hold a keep-alive connection, which close() waits for.
    provider.closeAllConnections()
    await new Promise<void>((resolve, reject) =>
      provider.close((error) => (error ? reject(error) : resolve()))
    )
  }
})

test('a failed save keeps the sync dialog open with its error and selection', async ({
  page,
}) => {
  const { provider, port } = await startProvider()
  let channelId: number | undefined
  const channelName = `e2e-multikey-select-fail-${Date.now()}`
  try {
    await loginAsRoot(page)
    channelId = await createChannel(page, channelName, port)
    const keys = await readKeys(page, channelId)

    const manager = await openManager(page, channelName)
    await manager
      .getByRole('button', { name: 'Sync models from upstream', exact: true })
      .click()
    const sync = page.getByRole('dialog', {
      name: 'Sync models from upstream',
      exact: true,
    })
    await expect(sync).toBeVisible()
    const firstKey = keys[0]
    if (!firstKey) throw new Error('The channel has no saved Keys')
    const first = sync.getByRole('group', {
      name: `Models for Key ${firstKey.id}`,
      exact: true,
    })
    await first
      .getByRole('checkbox', { name: 'alpha-one', exact: true })
      .check()

    await page.route('**/api/channel/multi_key/manage', async (route) => {
      const body = route.request().postDataJSON() as { apply?: boolean }
      if (!body?.apply) {
        await route.fallback()
        return
      }
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          success: false,
          message: 'Key scope update failed',
        }),
      })
    })
    await sync.getByRole('button', { name: 'Apply', exact: true }).click()

    await expect(sync.getByText('Key scope update failed')).toBeVisible()
    await expect(sync).toBeVisible()
    await expect(
      first.getByRole('checkbox', { name: 'alpha-one', exact: true })
    ).toBeChecked()
    // A failed write leaves the preview retryable, so Apply stays available.
    await expect(
      sync.getByRole('button', { name: 'Apply', exact: true })
    ).toBeEnabled()

    await page.unroute('**/api/channel/multi_key/manage')
    expect(await readKeys(page, channelId)).toEqual(keys)
  } finally {
    if (channelId) {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
    // The gateway may hold a keep-alive connection, which close() waits for.
    provider.closeAllConnections()
    await new Promise<void>((resolve, reject) =>
      provider.close((error) => (error ? reject(error) : resolve()))
    )
  }
})

test('a real batch model fetch overwrites by default and appends after switching the mode', async ({
  page,
}) => {
  const { provider, port } = await startProvider()
  let channelId: number | undefined
  const channelName = `e2e-multikey-mode-${Date.now()}`
  try {
    await loginAsRoot(page)
    channelId = await createChannel(page, channelName, port)
    const keys = await readKeys(page, channelId)
    expect(keys).toHaveLength(2)
    const [firstKey, secondKey] = keys

    // Saved scopes that the upstream no longer serves make replace and append
    // observably different: replace must drop them, append must keep them.
    for (const [key, saved] of [
      [firstKey, ['legacy-alpha']],
      [secondKey, ['legacy-beta']],
    ] as const) {
      await apiRequest(page, '/api/channel/multi_key/manage', {
        method: 'POST',
        data: {
          channel_id: channelId,
          action: 'set_key_models',
          key_entry_id: key.id,
          expected_rev: key.rev,
          models: saved,
          scope_mode: 'allowlist',
        },
      })
    }

    const manager = await openManager(page, channelName)
    await manager
      .getByRole('button', { name: 'Sync models from upstream', exact: true })
      .click()
    const sync = page.getByRole('dialog', {
      name: 'Sync models from upstream',
      exact: true,
    })
    await expect(sync).toBeVisible()

    const mode = sync.getByRole('group', {
      name: 'Apply fetched models',
      exact: true,
    })
    // The default is replace, so an untouched sync never silently merges.
    await expect(
      mode.getByRole('button', { name: 'Replace all', exact: true })
    ).toHaveAttribute('aria-pressed', 'true')
    await expect(
      mode.getByRole('button', { name: 'Append to list', exact: true })
    ).toHaveAttribute('aria-pressed', 'false')

    const first = sync.getByRole('group', {
      name: `Models for Key ${firstKey.id}`,
      exact: true,
    })
    const second = sync.getByRole('group', {
      name: `Models for Key ${secondKey.id}`,
      exact: true,
    })
    await first
      .getByRole('checkbox', { name: 'alpha-one', exact: true })
      .check()
    await second
      .getByRole('checkbox', { name: 'beta-one', exact: true })
      .check()
    await sync.getByRole('button', { name: 'Apply', exact: true }).click()
    await expect(sync).toHaveCount(0)

    // Replace drops every saved model the user did not select.
    const replaced = await readKeys(page, channelId)
    expect(replaced.find((entry) => entry.id === firstKey.id)?.models).toEqual([
      'alpha-one',
    ])
    expect(replaced.find((entry) => entry.id === secondKey.id)?.models).toEqual(
      ['beta-one']
    )

    // Reopening starts from replace again and the previous selection is gone.
    const reopenedManager = await openManager(page, channelName)
    await reopenedManager
      .getByRole('button', { name: 'Sync models from upstream', exact: true })
      .click()
    const secondSync = page.getByRole('dialog', {
      name: 'Sync models from upstream',
      exact: true,
    })
    await expect(secondSync).toBeVisible()
    const secondMode = secondSync.getByRole('group', {
      name: 'Apply fetched models',
      exact: true,
    })
    await expect(
      secondMode.getByRole('button', { name: 'Replace all', exact: true })
    ).toHaveAttribute('aria-pressed', 'true')

    await secondMode
      .getByRole('button', { name: 'Append to list', exact: true })
      .click()
    await expect(
      secondMode.getByRole('button', { name: 'Append to list', exact: true })
    ).toHaveAttribute('aria-pressed', 'true')

    const firstAgain = secondSync.getByRole('group', {
      name: `Models for Key ${firstKey.id}`,
      exact: true,
    })
    const secondAgain = secondSync.getByRole('group', {
      name: `Models for Key ${secondKey.id}`,
      exact: true,
    })
    await firstAgain
      .getByRole('checkbox', { name: 'alpha-two', exact: true })
      .check()
    await secondAgain
      .getByRole('checkbox', { name: 'beta-two', exact: true })
      .check()
    await secondSync.getByRole('button', { name: 'Apply', exact: true }).click()
    await expect(secondSync).toHaveCount(0)

    // Append keeps the previously committed scopes and adds the new models.
    const appended = await readKeys(page, channelId)
    expect(appended.find((entry) => entry.id === firstKey.id)?.models).toEqual([
      'alpha-one',
      'alpha-two',
    ])
    expect(appended.find((entry) => entry.id === secondKey.id)?.models).toEqual(
      ['beta-one', 'beta-two']
    )
  } finally {
    if (channelId) {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
    // The gateway may hold a keep-alive connection, which close() waits for.
    provider.closeAllConnections()
    await new Promise<void>((resolve, reject) =>
      provider.close((error) => (error ? reject(error) : resolve()))
    )
  }
})
