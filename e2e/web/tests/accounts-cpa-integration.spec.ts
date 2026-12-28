import { spawn, spawnSync, type ChildProcess } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, rm } from 'node:fs/promises'
import { createServer, type Server } from 'node:http'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import {
  expect,
  test,
  type Browser,
  type Page,
  type TestInfo,
} from '@playwright/test'

import globalSetup from '../global-setup'
import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'
import {
  startFakeCpaUpstream,
  type FakeCpaUpstream,
} from './helpers/cpa-upstream'

// Real-backend accounts/CPA integration. The gateway is the built binary in
// front of a throwaway SQLite database, and CPA is a local fake that speaks the
// real /v0/management contract. The three endpoints this spec covers
// (/api/account/batch/refresh-usage, /api/account/batch/update,
// /api/cpa/sources/:id/credentials/status) are never mocked here.
test.skip(
  !process.env.E2E_APP_BINARY,
  'The real-backend accounts fixture launches the built application binary'
)

async function listenOnLoopback(server: Server): Promise<number> {
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const address = server.address()
  if (!address || typeof address === 'string')
    throw new Error('No loopback port')
  return address.port
}

async function closeServer(server: Server) {
  await new Promise<void>((done, reject) =>
    server.close((error) => (error ? reject(error) : done()))
  )
}

// start-server.ts forwards SIGTERM on POSIX. Windows cannot deliver it to the
// launcher's own child, so end that process tree explicitly and keep the
// temporary store removable.
function stopLauncher(launcher: ChildProcess) {
  if (launcher.exitCode !== null || launcher.signalCode !== null) return
  if (process.platform === 'win32' && launcher.pid) {
    spawnSync('taskkill', ['/pid', String(launcher.pid), '/T', '/F'], {
      stdio: 'ignore',
    })
    return
  }
  launcher.kill('SIGTERM')
}

interface RealBackend {
  page: Page
  baseURL: string
}

// One isolated gateway per attempt: a fresh SQLite store and a fresh fake CPA
// upstream, so a persisted snapshot or a toggled credential never leaks
// between cases.
const integration = test.extend<{ backend: RealBackend; cpa: FakeCpaUpstream }>(
  {
    cpa: async ({}, use) => {
      const upstream = await startFakeCpaUpstream(
        'synthetic-cpa-management-key',
        [
          {
            auth_index: 'claude-row',
            name: 'claude.json',
            provider: 'claude',
            account_type: 'oauth',
            status: 'active',
          },
          {
            auth_index: 'codex-row',
            name: 'codex.json',
            provider: 'codex',
            account_type: 'oauth',
            status: 'active',
          },
          {
            auth_index: 'kimi-row',
            name: 'kimi.json',
            provider: 'kimi',
            account_type: 'oauth',
            status: 'active',
          },
          {
            auth_index: 'xai-row',
            name: 'xai.json',
            provider: 'xai',
            account_type: 'oauth',
            status: 'active',
          },
          {
            auth_index: 'antigravity-row',
            name: 'antigravity.json',
            provider: 'antigravity',
            account_type: 'oauth',
            status: 'active',
            project_id: 'synthetic-project',
          },
        ]
      )
      try {
        await use(upstream)
      } finally {
        await upstream.close()
      }
    },
    backend: async ({ browser, cpa }, use, testInfo: TestInfo) => {
      const binary = process.env.E2E_APP_BINARY
      if (!binary)
        throw new Error(
          'The real-backend accounts fixture needs E2E_APP_BINARY'
        )
      const reservation = createServer()
      const port = await listenOnLoopback(reservation)
      await closeServer(reservation)
      const baseURL = `http://127.0.0.1:${port}`
      const launcher = fileURLToPath(
        new URL('../start-server.ts', import.meta.url)
      )
      const dir = await mkdtemp(join(tmpdir(), 'accounts-cpa-'))
      const server = spawn('bun', [launcher], {
        cwd: dir,
        stdio: 'ignore',
        env: {
          ...process.env,
          E2E_APP_BINARY: resolve(binary),
          E2E_SQLITE_PATH: join(dir, 'accounts.sqlite'),
          HOST: '127.0.0.1',
          PORT: String(port),
        },
      })
      const closed = new Promise<void>((done) =>
        server.once('close', () => done())
      )
      let context: Awaited<ReturnType<Browser['newContext']>> | undefined
      try {
        await once(server, 'spawn')
        await expect
          .poll(
            async () => {
              if (server.exitCode !== null || server.signalCode !== null) {
                throw new Error(
                  'The isolated accounts gateway exited before setup'
                )
              }
              try {
                const status = await fetch(`${baseURL}/api/setup`)
                return await status.json()
              } catch {
                return null
              }
            },
            { timeout: 60_000 }
          )
          .toMatchObject({ success: true, data: { status: false } })

        const original = process.env.E2E_BASE_URL
        try {
          process.env.E2E_BASE_URL = baseURL
          await globalSetup(testInfo.config)
        } finally {
          if (original === undefined) delete process.env.E2E_BASE_URL
          else process.env.E2E_BASE_URL = original
        }
        context = await browser.newContext({ baseURL, locale: 'en-US' })
        const page = await context.newPage()
        await loginAsRoot(page)
        // Register the one real CPA source through the documented API. The
        // management key needs password step-up, exactly as the dialog would.
        const proof = await apiRequest<{ proof_token: string }>(
          page,
          '/api/verify',
          {
            method: 'POST',
            data: {
              method: 'password',
              password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
              scope: 'cpa.settings.update',
              context: {
                base_url: cpa.url,
                revision: 'source:create',
                key_action: 'replace',
              },
            },
          }
        )
        await apiRequest(page, '/api/cpa/sources', {
          method: 'POST',
          headers: { 'X-Security-Proof': proof.data?.proof_token ?? '' },
          data: {
            name: 'Local CPA',
            base_url: cpa.url,
            management_key: cpa.managementKey,
            enabled: true,
          },
        })
        await use({ page, baseURL })
      } finally {
        await context?.close()
        stopLauncher(server)
        await closed
        await rm(dir, {
          recursive: true,
          force: true,
          maxRetries: 5,
          retryDelay: 200,
        })
      }
    },
  }
)

async function createLocalAccount(page: Page, name: string) {
  const created = await apiRequest<{ id: number; name: string }>(
    page,
    '/api/account/',
    {
      method: 'POST',
      data: {
        name,
        platform: 'anthropic',
        type: 'oauth',
        credentials: { access_token: 'synthetic-local-account-token' },
      },
    }
  )
  if (!created.data?.id)
    throw new Error(`Failed to create local account ${name}`)
  return created.data
}

integration.describe.configure({ timeout: 120_000 })

integration(
  'CPA usage survives a page reload and non-codex platforms show numbers',
  async ({ backend, cpa }, testInfo) => {
    const { page } = backend
    await page.goto('/accounts')
    await expect(
      page.getByRole('heading', { name: 'Accounts', exact: true })
    ).toBeVisible()
    // Design 12-24: statistics come from the server over all matching
    // credentials, across local accounts and CPA sources.
    await expect(
      page.getByRole('group', { name: 'Account statistics', exact: true })
    ).toBeVisible()
    await expect(
      page.getByRole('group', { name: 'Account statistics', exact: true })
    ).toHaveAttribute('title', 'Statistics cover all matching credentials')

    // The usage values come from the fixed samples on the fake CPA upstream.
    // Every platform except claude/codex uses quota buckets instead of windows.
    const usageRows = [
      { name: 'claude.json', window: 'five-hour', value: '12.5%' },
      { name: 'codex.json', window: 'primary', value: '21%' },
      { name: 'kimi.json', window: 'kimi-5h', value: '60%' },
      { name: 'xai.json', window: 'xai-weekly', value: '42.5%' },
      {
        name: 'antigravity.json',
        window: 'antigravity-gemini-2.5-pro',
        value: '75%',
      },
    ]
    for (const item of usageRows) {
      const row = page.getByRole('row', {
        name: new RegExp(item.name.replace('.', '\\.')),
      })
      // Design 12-24 rule 4: every row action is an icon-only button named by
      // its aria-label; the refresh button is `Refresh usage for <name>`.
      const refresh = row.getByRole('button', {
        name: `Refresh usage for ${item.name}`,
        exact: true,
      })
      await expect(refresh).toHaveAttribute(
        'aria-label',
        `Refresh usage for ${item.name}`
      )
      await expect(refresh).toHaveText('')
      await refresh.click()
      await expect(
        row.locator(`[data-usage-window="${item.window}"]`)
      ).toContainText(item.value)
    }

    // Every API-call used the $TOKEN$ placeholder, never a clear credential.
    expect(cpa.apiCalls.length).toBeGreaterThanOrEqual(usageRows.length)
    for (const call of cpa.apiCalls) {
      expect((call.header as Record<string, string>).Authorization).toBe(
        'Bearer $TOKEN$'
      )
    }

    // Reload and confirm every value is served from the persisted snapshot.
    await page.reload()
    await expect(
      page.getByRole('heading', { name: 'Accounts', exact: true })
    ).toBeVisible()
    for (const item of usageRows) {
      const row = page.getByRole('row', {
        name: new RegExp(item.name.replace('.', '\\.')),
      })
      await expect(
        row.locator(`[data-usage-window="${item.window}"]`)
      ).toContainText(item.value)
    }
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 1000 })
      const first = page.getByRole(width === 390 ? 'group' : 'row', {
        name: /claude\.json/,
      })
      await expect(first).toBeVisible()
      await testInfo.attach(`accounts-cpa-${width}`, {
        body: await page.screenshot({ animations: 'disabled' }),
        contentType: 'image/png',
      })
    }
  }
)

integration(
  'mixed local and CPA selection toggles both and names the failure',
  async ({ backend, cpa }) => {
    const { page } = backend
    const local = await createLocalAccount(page, 'Local mix account')
    await page.goto('/accounts')
    const localRow = page.getByRole('row', {
      name: `Details #${local.id}: Local mix account`,
      exact: true,
    })
    await expect(localRow).toBeVisible()
    // Design 12-24: statistics are the server's counts over all matching
    // credentials, not the counts of the current page.
    await expect(
      page.getByRole('group', { name: 'Account statistics', exact: true })
    ).toBeVisible()
    await expect(
      page.getByRole('group', { name: 'Account statistics', exact: true })
    ).toHaveAttribute('title', 'Statistics cover all matching credentials')
    const kimiRow = page.getByRole('row', { name: /kimi\.json/ })
    const xaiRow = page.getByRole('row', { name: /xai\.json/ })
    // Design 12-24 rule 4: the local row keeps its icon-only Edit action, and
    // the batch edit button stays in the bulk toolbar.
    const localEdit = localRow.getByRole('button', {
      name: 'Edit',
      exact: true,
    })
    await expect(localEdit).toHaveAttribute('aria-label', 'Edit')
    await expect(localEdit).toHaveText('')
    const localMore = localRow.getByRole('button', {
      name: 'More actions for Local mix account',
      exact: true,
    })
    await expect(localMore).toHaveAttribute(
      'aria-label',
      'More actions for Local mix account'
    )
    await expect(localMore).toHaveText('')
    for (const [row, label] of [
      [localRow, 'Local mix account'],
      [kimiRow, 'kimi.json'],
      [xaiRow, 'xai.json'],
    ] as const) {
      await expect(
        row.getByRole('button', {
          name: `Refresh usage for ${label}`,
          exact: true,
        })
      ).toHaveAttribute('aria-label', `Refresh usage for ${label}`)
    }

    // One CPA credential fails on the upstream status endpoint; the other
    // credentials in the same source must still be toggled, and the toast must
    // name the failed one.
    cpa.failStatusAuthIndex = 'xai-row'
    await expect(localRow.getByRole('checkbox').first()).toBeVisible()
    await localRow.getByRole('checkbox').first().check()
    await kimiRow.getByRole('checkbox').first().check()
    await xaiRow.getByRole('checkbox').first().check()
    await page
      .getByRole('toolbar', {
        name: 'Bulk actions for 3 selected records',
        exact: true,
      })
      .getByRole('button', { name: 'More', exact: true })
      .click()
    await page.getByRole('menuitem', { name: 'Disable', exact: true }).click()

    const toast = page
      .locator('[data-sonner-toast]')
      .filter({ hasText: 'xai.json' })
    await expect(toast).toBeVisible()
    await expect(toast).toContainText('Content not found.')
    expect(
      cpa.statusCalls.some(
        (call) => call.auth_index === 'xai-row' && call.disabled
      )
    ).toBe(true)
    expect(
      cpa.statusCalls.some(
        (call) => call.auth_index === 'kimi-row' && call.disabled
      )
    ).toBe(true)

    const stored = await apiRequest<{
      items: { id: number; status: string }[]
    }>(page, '/api/account/', {
      params: { keyword: 'Local mix account' },
    })
    expect(
      stored.data?.items.find((item) => item.id === local.id)?.status
    ).toBe('disabled')

    await page.reload()
    await expect(localRow.getByText('Disabled', { exact: true })).toBeVisible()
    await expect(
      page
        .getByRole('row', { name: /kimi\.json/ })
        .getByText('Disabled', { exact: true })
    ).toBeVisible()
    await expect(
      page
        .getByRole('row', { name: /xai\.json/ })
        .getByText('Healthy', { exact: true })
    ).toBeVisible()
  }
)

integration('batch edit persists after a reload', async ({ backend }) => {
  const { page } = backend
  const created = await createLocalAccount(page, 'Batch edit target')
  await page.goto('/accounts')
  const row = page.getByRole('row', {
    name: `Details #${created.id}: Batch edit target`,
    exact: true,
  })
  await expect(row).toBeVisible()
  // Design 12-24 rule 4: the local row keeps its icon-only Edit action; the
  // Batch edit button stays in the bulk toolbar.
  const edit = row.getByRole('button', { name: 'Edit', exact: true })
  await expect(edit).toHaveAttribute('aria-label', 'Edit')
  await expect(edit).toHaveText('')
  const more = row.getByRole('button', {
    name: 'More actions for Batch edit target',
    exact: true,
  })
  await expect(more).toHaveAttribute(
    'aria-label',
    'More actions for Batch edit target'
  )
  await expect(more).toHaveText('')
  // Scheduling numbers are a column the administrator turns on; the choice
  // stays after a reload.
  await page.getByRole('button', { name: 'View', exact: true }).click()
  await page
    .getByRole('menuitemcheckbox', { name: 'Scheduling', exact: true })
    .click()
  await page.keyboard.press('Escape')
  await expect(row.getByText('P', { exact: true })).toBeVisible()
  await row.getByRole('checkbox').first().check()
  await page.getByRole('button', { name: 'Batch edit', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Batch edit', exact: true })
  await dialog
    .getByRole('checkbox', { name: 'Rate multiplier', exact: true })
    .check()
  await dialog
    .getByRole('textbox', { name: 'Rate multiplier value', exact: true })
    .fill('0.5')
  await dialog.getByRole('checkbox', { name: 'Priority', exact: true }).check()
  await dialog
    .getByRole('textbox', { name: 'Priority value', exact: true })
    .fill('7')
  await dialog
    .getByRole('button', { name: 'Save changes', exact: true })
    .click()
  await expect(dialog).toHaveCount(0)

  // Batch-edit inputs intentionally start empty on each open; verify the
  // persisted values through the real API and the visible row details.
  const stored = await apiRequest<{
    items: { id: number; priority: number; rate_multiplier: number }[]
  }>(page, '/api/account/', { params: { keyword: 'Batch edit target' } })
  expect(
    stored.data?.items.find((item) => item.id === created.id)
  ).toMatchObject({
    priority: 7,
    rate_multiplier: 0.5,
  })

  await page.reload()
  await expect(row.getByText('P', { exact: true }).locator('..')).toContainText(
    '7'
  )
  await row.getByText('Batch edit target', { exact: true }).click()
  const details = page.getByRole('dialog', {
    name: 'Account details',
    exact: true,
  })
  await expect(details).toBeVisible()
  const priority = details.getByText('Priority', { exact: true }).locator('..')
  const multiplier = details
    .getByText('Rate multiplier', { exact: true })
    .locator('..')
  await expect(priority.getByText('7', { exact: true })).toBeVisible()
  await expect(multiplier.getByText('0.5', { exact: true })).toBeVisible()
})
