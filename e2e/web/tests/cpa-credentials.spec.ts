import { expect, test, type Page, type Request } from '@playwright/test'

import { accountFilters } from './helpers/accounts'
import { loginAsRoot } from './helpers/auth'

/** Saving a management key is authorized by the signed-in session alone. */
async function saveCpaSource(page: Page): Promise<void> {
  const createdReceipt = page.waitForResponse((response) => {
    const request = response.request()
    return (
      new URL(request.url()).pathname === '/api/cpa/sources' &&
      request.method() === 'POST'
    )
  })
  await page
    .getByRole('dialog', { name: 'Add CPA source', exact: true })
    .getByRole('button', { name: 'Save changes', exact: true })
    .click()
  const created = await createdReceipt
  expect(created.status()).toBe(200)
  expect((await created.json()).success).toBe(true)
  expect(created.request().headers()['x-security-proof']).toBeUndefined()
  await expect(
    page.getByRole('dialog', { name: 'Security verification', exact: true })
  ).toHaveCount(0)
}

for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`unified accounts multi-CPA sources draft probe and usage at ${width} in ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 1000 })
      await page.addInitScript(
        (mode) => localStorage.setItem('theme', mode),
        theme
      )
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)

      interface MockSource {
        id: number
        name: string
        base_url: string
        key_configured: boolean
        enabled: boolean
        auth_failed_at: number
        revision: string
        created_time: number
        updated_time: number
      }

      const sources: MockSource[] = [
        {
          id: 1,
          name: 'Primary CPA',
          base_url: 'https://cpa-primary.invalid',
          key_configured: true,
          enabled: true,
          auth_failed_at: 0,
          revision: 'rev-1',
          created_time: 100,
          updated_time: 100,
        },
      ]
      let nextId = 2
      let stopped = false
      let probes = 0
      let utilization = 0
      const verificationRequests: Request[] = []
      const sourceWrites: Request[] = []
      page.on('request', (request) => {
        const path = new URL(request.url()).pathname
        if (path === '/api/verify' && request.method() === 'POST')
          verificationRequests.push(request)
        if (path === '/api/cpa/sources' && request.method() === 'POST')
          sourceWrites.push(request)
      })

      const credPrimary = {
        source_id: 1,
        source_name: 'Primary CPA',
        auth_index: 'synthetic-cpa-claude',
        name: 'Synthetic CPA Claude',
        provider: 'claude',
        status: 'active',
        disabled: false,
        unavailable: false,
        account_type: 'oauth',
        plan_type: 'pro',
        last_refresh: '2030-01-02T03:04:05Z',
        quota: { signals: {} },
        success: 0,
        failed: 0,
      }
      const credSecond = {
        source_id: 2,
        source_name: 'cpa.azurekiln.cn',
        auth_index: 'synthetic-cpa-codex',
        name: 'Synthetic CPA Codex',
        provider: 'codex',
        status: 'active',
        disabled: false,
        unavailable: false,
        account_type: 'oauth',
        plan_type: 'plus',
        last_refresh: '2030-01-02T03:04:05Z',
        quota: { signals: {} },
        success: 0,
        failed: 0,
      }

      const cpaRow = (credential: typeof credPrimary) => ({
        kind: 'cpa',
        row_id: `cpa:${credential.source_id}:${credential.auth_index}`,
        source_key: `cpa:${credential.source_id}`,
        source_id: credential.source_id,
        source_name: credential.source_name,
        source_label: `CPA · ${credential.source_name}`,
        name: credential.name,
        platform: credential.provider === 'codex' ? 'openai' : 'anthropic',
        type: credential.account_type,
        status: credential.status,
        pinned: false,
        hidden: false,
        group_name: '',
        tags: [],
        credential,
      })

      // The unified Accounts table lists from /api/account/credentials; the
      // server merges local accounts with every source's credentials there.
      await page.route(
        /\/api\/account\/credentials(?:\?.*)?$/,
        async (route) => {
          const url = new URL(route.request().url())
          const source = url.searchParams.get('source') ?? 'all'
          const rows = [
            ...(sources.some((s) => s.id === 1 && s.enabled)
              ? [cpaRow(credPrimary)]
              : []),
            ...(sources.some((s) => s.id === 2 && s.enabled)
              ? [cpaRow(credSecond)]
              : []),
          ].filter(
            (row) =>
              source === 'all' || source === 'cpa' || source === row.source_key
          )
          const size = Number(url.searchParams.get('page_size') ?? 20)
          const page = Number(url.searchParams.get('p') ?? 1)
          const start = (page - 1) * size
          await route.fulfill({
            json: {
              success: true,
              data: {
                items: rows.slice(start, start + size),
                total: rows.length,
                page,
                page_size: size,
                groups: [],
                errors: [],
              },
            },
          })
        }
      )
      await page.route('**/api/account/groups**', (route) =>
        route.fulfill({ json: { success: true, data: { items: [] } } })
      )

      await page.route('**/api/cpa/sources**', async (route) => {
        const request = route.request()
        const url = new URL(request.url())
        const path = url.pathname
        if (path === '/api/cpa/sources' && request.method() === 'GET') {
          await route.fulfill({ json: { success: true, data: sources } })
          return
        }
        if (path === '/api/cpa/sources' && request.method() === 'POST') {
          const body = request.postDataJSON() as {
            name?: string
            base_url: string
            enabled?: boolean
          }
          const host = new URL(body.base_url).host
          const created: MockSource = {
            id: nextId++,
            name: body.name?.trim() || host,
            base_url: body.base_url,
            key_configured: true,
            enabled: body.enabled ?? true,
            auth_failed_at: 0,
            revision: `rev-${nextId}`,
            created_time: 101,
            updated_time: 101,
          }
          sources.push(created)
          await route.fulfill({ json: { success: true, data: created } })
          return
        }
        if (path === '/api/cpa/sources/test' && request.method() === 'POST') {
          probes++
          const body = request.postDataJSON() as {
            id?: number
            base_url?: string
            management_key?: string
          }
          if (body.id === 1) {
            expect(body.base_url).toBe(sources[0].base_url)
            expect(body.management_key).toBeUndefined()
            stopped = false
            utilization = 37
            sources[0].auth_failed_at = 0
            await route.fulfill({
              json: {
                success: true,
                data: { items: [credPrimary], fetched_at: 102 },
              },
            })
            return
          }
          expect(body.base_url).toBe('https://cpa.azurekiln.cn')
          expect(body.management_key).toBe('synthetic-second-cpa-key')
          await route.fulfill({
            json: {
              success: true,
              data: { items: [credSecond], fetched_at: 102 },
            },
          })
          return
        }
        if (
          path === '/api/cpa/sources/credentials' &&
          request.method() === 'GET'
        ) {
          const filterId = Number(url.searchParams.get('source_id') ?? 0)
          const items = [
            ...(sources.some((s) => s.id === 1 && s.enabled)
              ? [credPrimary]
              : []),
            ...(sources.some((s) => s.id === 2 && s.enabled)
              ? [credSecond]
              : []),
          ].filter((item) => !filterId || item.source_id === filterId)
          await route.fulfill({
            json: {
              success: true,
              data: { items, errors: [], fetched_at: 100 },
            },
          })
          return
        }
        await route.abort()
      })
      await page.route(
        /\/api\/account\/batch\/refresh-usage(?:\?.*)?$/,
        async (route) => {
          const body = route.request().postDataJSON() as {
            cpa?: { source_id: number; auth_index: string }[]
          }
          const cpa = body.cpa ?? []
          const items = cpa.map((item) => {
            if (stopped) {
              return {
                ...item,
                kind: 'cpa',
                success: false,
                code: 'CPA_OUTCOME_UNKNOWN',
                error_class: 'uncertain',
                message: 'Please try again later.',
              }
            }
            return {
              ...item,
              kind: 'cpa',
              success: true,
              usage_snapshot: {
                usage: {
                  fetched_at: 101,
                  five_hour: { utilization, resets_at: '2030-01-02T03:04:05Z' },
                  seven_day: { utilization: 73 },
                },
                fetched_at: 101,
              },
            }
          })
          await route.fulfill({ json: { success: true, data: { items } } })
        }
      )

      await page.goto('/accounts')
      await expect(
        page.getByRole('heading', { name: 'Accounts', exact: true })
      ).toBeVisible()
      // Unified view: no separate CPA or new-api tabs.
      await expect(
        page.getByRole('tab', { name: 'CPA', exact: true })
      ).toHaveCount(0)
      await expect(
        page.getByRole('tab', { name: 'new-api accounts', exact: true })
      ).toHaveCount(0)

      const rowRole = width === 390 ? 'group' : 'row'
      const row = page.getByRole(rowRole, { name: /Synthetic CPA Claude/ })
      await expect(row).toBeVisible()
      await expect(row.getByText('Primary CPA', { exact: true })).toBeVisible()
      // The server reads the usage of a new credential on its own.
      await expect(
        row.getByText('Waiting for the first refresh', { exact: true })
      ).toBeVisible()
      await expect(
        page
          .getByRole('button', { name: 'Add credential', exact: true })
          .first()
      ).toBeVisible()
      // Design 12-24 rule 4: CPA rows are icon-only buttons named by their
      // aria-label; rule 9: at 390 each row is a single-column card.
      const claudeRefresh = row.getByRole('button', {
        name: 'Refresh usage for Synthetic CPA Claude',
        exact: true,
      })
      const claudeManage = row.getByRole('button', {
        name: 'Manage source',
        exact: true,
      })
      await expect(claudeRefresh).toHaveAttribute(
        'aria-label',
        'Refresh usage for Synthetic CPA Claude'
      )
      await expect(claudeRefresh).toHaveText('')
      await expect(claudeManage).toHaveAttribute('aria-label', 'Manage source')
      await expect(claudeManage).toHaveText('')
      if (width === 390) {
        await expect(page.getByRole('columnheader')).toHaveCount(0)
        const cardBox = (await row.boundingBox())!
        expect(cardBox.width).toBeLessThanOrEqual(width)
        expect(cardBox.x).toBeGreaterThanOrEqual(0)
        expect(cardBox.x + cardBox.width).toBeLessThanOrEqual(width)
        await expect(
          row.evaluate((element) => element.scrollWidth <= element.clientWidth)
        ).resolves.toBe(true)
        const actionBoxes = await Promise.all(
          [claudeRefresh, claudeManage].map(
            async (button) => (await button.boundingBox())!
          )
        )
        expect(
          actionBoxes.every(
            (box) =>
              box.x >= cardBox.x &&
              box.x + box.width <= cardBox.x + cardBox.width
          )
        ).toBe(true)
      }

      await row
        .getByRole('button', {
          name: 'Refresh usage for Synthetic CPA Claude',
          exact: true,
        })
        .click()
      await expect(
        row.getByRole('progressbar', { name: '5h', exact: true })
      ).toHaveAttribute('aria-valuenow', '0')
      await expect(row.getByText('0%', { exact: true })).toBeVisible()
      if (width === 390) {
        // Rule 9: the usage meter stays inside the single-column card.
        const cardBox = (await row.boundingBox())!
        const barBox = (await row
          .getByRole('progressbar', { name: '5h', exact: true })
          .boundingBox())!
        expect(barBox.width).toBeGreaterThan(0)
        expect(barBox.x + barBox.width).toBeLessThanOrEqual(
          cardBox.x + cardBox.width
        )
        await expect(page.getByRole('columnheader')).toHaveCount(0)
      }

      // Open CPA sources dialog, add a SECOND CPA source, and test BEFORE saving
      // and then save it; neither step asks for a verification.
      // The sources open next to the source filter.
      await accountFilters(page)
        .getByRole('button', { name: 'Manage sources (1)', exact: true })
        .click()
      let dialog = page.getByRole('dialog', {
        name: 'CPA sources',
        exact: true,
      })
      await dialog
        .getByRole('button', { name: 'Add CPA source', exact: true })
        .click()
      dialog = page.getByRole('dialog', { name: 'Add CPA source', exact: true })
      await dialog
        .getByLabel('Base URL', { exact: true })
        .fill('https://cpa.azurekiln.cn')
      await dialog
        .getByLabel('Management key', { exact: true })
        .fill('synthetic-second-cpa-key')
      const testBtn = dialog.getByRole('button', {
        name: 'Test CPA connection',
        exact: true,
      })
      await expect(testBtn).toBeEnabled()
      await testBtn.click()
      await expect(
        dialog.getByText('Connected (1 credentials)', { exact: true })
      ).toBeVisible()
      expect(probes).toBe(1)
      expect(verificationRequests).toHaveLength(0)
      expect(sourceWrites).toHaveLength(0)
      await saveCpaSource(page)
      expect(verificationRequests).toHaveLength(0)
      dialog = page.getByRole('dialog', { name: 'CPA sources', exact: true })
      await expect(
        dialog.getByText('cpa.azurekiln.cn', { exact: true })
      ).toBeVisible()
      expect(sourceWrites).toHaveLength(1)
      await dialog
        .locator('[data-slot=dialog-footer]')
        .getByRole('button', { name: 'Close', exact: true })
        .click()

      // Both CPA sources now appear together in the unified table.
      const secondRow = page.getByRole(rowRole, { name: /Synthetic CPA Codex/ })
      await expect(secondRow).toBeVisible()
      await expect(
        secondRow.getByText('cpa.azurekiln.cn', { exact: true })
      ).toBeVisible()
      await expect(
        secondRow.getByRole('button', {
          name: 'Refresh usage for Synthetic CPA Codex',
          exact: true,
        })
      ).toHaveAttribute('aria-label', 'Refresh usage for Synthetic CPA Codex')
      await expect(
        secondRow.getByRole('button', { name: 'Manage source', exact: true })
      ).toHaveAttribute('aria-label', 'Manage source')

      // Trigger unknown outcome on source 1, verify non-blocking alert, and recover via CPA sources dialog without 2FA.
      stopped = true
      await row
        .getByRole('button', {
          name: 'Refresh usage for Synthetic CPA Claude',
          exact: true,
        })
        .click()
      await expect(page.getByRole('alert')).toContainText(
        'Primary CPA: CPA request outcome is unknown. Test the connection to resume.'
      )
      await expect(
        row.getByRole('button', {
          name: 'Refresh usage for Synthetic CPA Claude',
          exact: true,
        })
      ).toBeDisabled()
      await page
        .getByRole('alert')
        .getByRole('button', { name: 'Manage source', exact: true })
        .click()
      dialog = page.getByRole('dialog', {
        name: 'Edit CPA source',
        exact: true,
      })
      await dialog
        .getByRole('button', { name: 'Test CPA connection', exact: true })
        .click()
      await expect(
        dialog.getByText('Connected (1 credentials)', { exact: true })
      ).toBeVisible()
      expect(probes).toBe(2)
      await dialog.getByRole('button', { name: 'Back', exact: true }).click()
      await page
        .getByRole('dialog', { name: 'CPA sources', exact: true })
        .locator('[data-slot=dialog-footer]')
        .getByRole('button', { name: 'Close', exact: true })
        .click()

      // A saved probe leaves revision and auth_failed_at unchanged. The same page
      // must drop the stop and display a new usage result, not its cached 0%.
      const refresh = row.getByRole('button', {
        name: 'Refresh usage for Synthetic CPA Claude',
        exact: true,
      })
      await expect(refresh).toBeEnabled()
      await expect(
        page.getByRole('alert').filter({ hasText: 'Primary CPA:' })
      ).toHaveCount(0)
      await refresh.click()
      await expect(
        row.getByRole('progressbar', { name: '5h', exact: true })
      ).toHaveAttribute('aria-valuenow', '37')
      await expect(secondRow).toBeVisible()

      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= innerWidth
        )
      ).toBe(true)
      // The document must fit its own viewport at both widths, so a 390px run
      // cannot pass by relying on the desktop layout.
      expect(
        await page.evaluate(() => document.documentElement.scrollWidth)
      ).toBeLessThanOrEqual(width)
      expect(
        await page.evaluate(() =>
          JSON.stringify({ ...localStorage, ...sessionStorage })
        )
      ).not.toContain('synthetic-second-cpa-key')
    })
  }
}

test('mixed account pages fill the last local page before continuing with CPA rows', async ({
  page,
}) => {
  await loginAsRoot(page)
  const locals = Array.from({ length: 21 }, (_, i) => ({
    id: i + 1,
    name: `Local row ${i + 1}`,
    platform: 'openai',
    type: 'apikey',
    status: 'active',
    concurrency: 1,
    priority: 1,
    rate_multiplier: 1,
  }))
  const credentials = Array.from({ length: 20 }, (_, i) => ({
    source_id: 1,
    auth_index: `index-${i}`,
    name: `CPA row ${i + 1}`,
    provider: 'claude',
    account_type: 'oauth',
    status: 'active',
    disabled: false,
    unavailable: false,
  }))
  const cpaCredentialRow = (credential: (typeof credentials)[number]) => ({
    kind: 'cpa',
    row_id: `cpa:${credential.source_id}:${credential.auth_index}`,
    source_key: `cpa:${credential.source_id}`,
    source_id: credential.source_id,
    source_name: 'Primary CPA',
    source_label: 'CPA · Primary CPA',
    name: credential.name,
    platform: credential.provider === 'codex' ? 'openai' : 'anthropic',
    type: credential.account_type,
    status: credential.status,
    pinned: false,
    hidden: false,
    group_name: '',
    tags: [],
    credential: {
      ...credential,
      quota: { signals: {} },
      success: 0,
      failed: 0,
    },
  })
  const localRow = (account: (typeof locals)[number]) => ({
    kind: 'local',
    row_id: `local:${account.id}`,
    source_key: 'local',
    source_label: 'Local',
    name: account.name,
    platform: account.platform,
    type: account.type,
    status: account.status,
    pinned: false,
    hidden: false,
    group_name: '',
    tags: [],
    account: {
      ...account,
      notes: '',
      credentials_masked: {},
      extra: {},
      extra_json: '{}',
      proxy_id: null,
      proxy_pending: false,
      error_message: '',
      schedulable: true,
      expires_at: 0,
      auto_pause_on_expired: false,
      usage_snapshot: null,
      usage_fetched_at: 1,
      created_time: 1,
      updated_time: 1,
    },
  })
  await page.route(/\/api\/account\/credentials(?:\?.*)?$/, async (route) => {
    const params = new URL(route.request().url()).searchParams
    const size = Number(params.get('page_size') ?? 20)
    const start = (Number(params.get('p') ?? 1) - 1) * size
    const rows = [...locals.map(localRow), ...credentials.map(cpaCredentialRow)]
    await route.fulfill({
      json: {
        success: true,
        data: {
          items: rows.slice(start, start + size),
          total: rows.length,
          page: Number(params.get('p') ?? 1),
          page_size: size,
          groups: [],
          stats: {
            all: rows.length,
            normal: rows.filter((row) => row.status === 'active').length,
            abnormal: rows.filter((row) => row.status === 'error').length,
            disabled: rows.filter((row) => row.status === 'disabled').length,
            hidden: 0,
          },
          errors: [],
        },
      },
    })
  })
  await page.route('**/api/account/groups**', (route) =>
    route.fulfill({ json: { success: true, data: { items: [] } } })
  )
  await page.route('**/api/cpa/sources', (route) =>
    route.fulfill({
      json: {
        success: true,
        data: [
          {
            id: 1,
            name: 'Primary CPA',
            base_url: 'https://cpa-primary.invalid',
            key_configured: true,
            enabled: true,
            auth_failed_at: 0,
            revision: 'rev-1',
          },
        ],
      },
    })
  )
  await page.route('**/api/cpa/sources/credentials', (route) =>
    route.fulfill({
      json: {
        success: true,
        data: { items: credentials, errors: [], fetched_at: 100 },
      },
    })
  )

  await page.goto('/accounts?pageSize=20')
  const next = page.getByRole('button', {
    name: 'Go to next page',
    exact: true,
  })
  const rows = page.getByRole('row', {
    name: /^(Details #\d+: Local|CPA) row /,
  })
  await expect(
    page
      .getByRole('group', { name: 'Account statistics', exact: true })
      .getByRole('button', { name: 'All 41', exact: true })
  ).toBeVisible()
  await expect(
    page.getByRole('group', { name: 'Account statistics', exact: true })
  ).toHaveAttribute('title', 'Statistics cover all matching credentials')
  await expect(rows).toHaveCount(20)
  await expect(rows.last()).toHaveAccessibleName('Details #20: Local row 20')
  await next.click()
  await expect(rows).toHaveCount(20)
  await expect(rows.first()).toHaveAccessibleName('Details #21: Local row 21')
  await expect(rows.nth(1)).toHaveAccessibleName('CPA row 1')
  await expect(rows.last()).toHaveAccessibleName('CPA row 19')
  await next.click()
  await expect(rows).toHaveCount(1)
  await expect(rows.first()).toHaveAccessibleName('CPA row 20')
  await expect(next).toBeDisabled()
  await page
    .getByRole('button', { name: 'Go to previous page', exact: true })
    .click()
  await expect(rows.last()).toHaveAccessibleName('CPA row 19')
})
