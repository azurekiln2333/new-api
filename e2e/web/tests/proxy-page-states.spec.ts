import {
  expect,
  test,
  type Locator,
  type Page,
  type TestInfo,
} from '@playwright/test'

import { loginAsRoot } from './helpers/auth'
import {
  expectNoSidewaysScroll,
  openEngineSettings,
  openSubscriptionImport,
  proxyTab,
} from './helpers/proxies'

const NOW = Math.floor(Date.now() / 1000)
const LONG_NODE =
  '香港 IEPL 专线 12 | 流媒体解锁 Netflix / Disney+ / YouTube Premium | 倍率 2.5x'
const LONG_PROXY =
  'Residential exit of the Hong Kong office, second line, only for billing accounts'

function proxy(id: number, name: string, change: object = {}) {
  return {
    id,
    name,
    protocol: 'socks5',
    host: `203.0.113.${id}`,
    port: 1080,
    status: 'active',
    expires_at: 0,
    expiry_warn_days: 7,
    expiring_soon: false,
    fallback_mode: 'none',
    backup_proxy_id: null,
    node_id: null,
    bound_account_count: 0,
    username_configured: true,
    password_configured: true,
    credentials_masked: { username: 'set', password: 'set' },
    selectable: true,
    availability: 'ready',
    sync_status: '',
    last_latency_ms: null,
    last_exit_ip: '',
    last_country: '',
    last_country_code: '',
    last_region: '',
    last_city: '',
    last_checked_at: 0,
    last_probe_status: '',
    created_time: NOW - 86_400,
    updated_time: NOW - 86_400,
    ...change,
  }
}

function connected(latency: number, country: string) {
  return {
    last_latency_ms: latency,
    last_exit_ip: '203.0.113.200',
    last_country: country,
    last_checked_at: NOW - 600,
    last_probe_status: 'pass',
  }
}

function failed(reason: string) {
  return { last_checked_at: NOW - 600, last_probe_status: reason }
}

const PROXIES = [
  proxy(1, '香港家宽', {
    ...connected(128, 'Hong Kong'),
    bound_account_count: 3,
  }),
  proxy(2, '东京办公室', connected(86, 'Japan')),
  proxy(3, LONG_PROXY, {
    ...connected(1240, 'Hong Kong'),
    protocol: 'http',
    host: 'residential-exit-second-line.hong-kong.example.com',
    port: 8080,
    bound_account_count: 12,
  }),
  proxy(4, 'Frankfurt', { ...connected(212, 'Germany'), expiring_soon: true }),
  proxy(5, 'London', { ...failed('timeout'), last_latency_ms: 95 }),
  proxy(6, 'New York', { ...failed('dns'), protocol: 'https', port: 443 }),
  proxy(7, 'Sydney', { selectable: false, availability: 'expired' }),
  proxy(8, 'Toronto', {
    status: 'disabled',
    selectable: false,
    availability: 'disabled',
  }),
  proxy(9, 'Singapore', { protocol: 'socks5h' }),
]

/** The server answers these on "Test all"; the others connect. */
const TEST_FAILURES: Record<number, string> = { 5: 'timeout', 6: 'tls' }

function node(id: number, name: string, type: string, change: object = {}) {
  return {
    id,
    name,
    type,
    server: `node-${id}.example.com`,
    port: 443,
    supported: true,
    enabled: false,
    sync_status: 'disabled',
    engine_status: 'disabled',
    listener_port: null,
    group_ids: [],
    group_names: ['自动选择'],
    chain_next: '',
    ...change,
  }
}

function running(id: number, change: object = {}) {
  return {
    enabled: true,
    sync_status: 'synced',
    engine_status: 'ready',
    engine_applied: 4,
    engine_total: 4,
    listener_port: 17_890 + id,
    proxy_id: 1000 + id,
    ...change,
  }
}

const AIRPORT_NODES = [
  ...Array.from({ length: 11 }, (_, index) =>
    node(index + 1, `香港 ${index + 1}`, 'trojan', {
      ...running(index + 1, connected(58 + index * 7, 'Hong Kong')),
      group_names: ['节点选择', '自动选择', '流媒体'],
    })
  ),
  node(12, LONG_NODE, 'vless', {
    ...running(12, connected(64, 'Hong Kong')),
    group_names: ['节点选择', '自动选择', '流媒体', '故障转移'],
  }),
  ...Array.from({ length: 8 }, (_, index) =>
    node(index + 21, `日本 ${index + 1}`, 'hysteria2', {
      group_names: ['自动选择'],
    })
  ),
  node(31, '新加坡 1', 'vmess', running(31, failed('timeout'))),
  node(32, '新加坡 2', 'vmess', {
    ...running(32),
    sync_status: 'failed',
    engine_status: 'failed',
    engine_applied: 0,
    engine_reason: 'listener_failed',
  }),
  node(33, '新加坡 3', 'vmess', {
    ...running(33),
    sync_status: 'pending',
    engine_status: 'pending',
    engine_applied: 1,
  }),
  node(34, '美国 1', 'tuic', {
    supported: false,
    unsupported_reason: 'This node disabled certificate verification',
    group_names: [],
  }),
  node(41, '美国家宽落地', 'socks5', {
    ...running(41, connected(243, 'United States')),
    chain_next: '流媒体',
    group_names: ['节点选择'],
  }),
  node(42, '英国家宽落地', 'socks5', {
    ...running(42, connected(301, 'United Kingdom')),
    chain_next: '香港 1',
    group_names: ['节点选择'],
  }),
]

const BACKUP_NODES = ['A', 'B', 'C'].map((name, index) =>
  node(51 + index, `备用 ${name}`, 'ss', { group_names: [] })
)

const HONG_KONG = Array.from({ length: 11 }, (_, index) => `香港 ${index + 1}`)

function group(id: number, name: string, type: string, members: string[]) {
  return node(id, name, type, {
    server: '',
    port: 0,
    group_names: [],
    members,
  })
}

const AIRPORT_GROUPS = [
  {
    ...group(61, '节点选择', 'select', [
      '自动选择',
      'DIRECT',
      ...HONG_KONG,
      '美国家宽落地',
    ]),
    ...running(61, connected(66, 'Hong Kong')),
  },
  {
    ...group(62, '自动选择', 'url-test', HONG_KONG),
    ...running(62, connected(58, 'Hong Kong')),
  },
  group(63, '流媒体', 'select', HONG_KONG),
  group(64, '故障转移', 'fallback', ['香港 1', '日本 1', '新加坡 1']),
  group(65, '负载均衡', 'load-balance', ['日本 1', '日本 2']),
]

function exitGroup(id: number, name: string, kind: string, change = {}) {
  return {
    id: String(id),
    name,
    description: '',
    enabled: true,
    revision: 1,
    endpoint_ids: [],
    eligible_count: 1,
    bound_channel_count: 0,
    kind,
    source_subscription_id: '1',
    source_name: name,
    ...change,
  }
}

const EXIT_GROUPS = [
  exitGroup(71, '节点选择', 'select', {
    selected: '自动选择',
    bound_channel_count: 2,
  }),
  exitGroup(72, '自动选择', 'url-test'),
  exitGroup(73, '流媒体', 'select', { selected: '香港 2' }),
  exitGroup(74, '故障转移', 'fallback'),
  exitGroup(75, '负载均衡', 'load-balance'),
]

const SUBSCRIPTIONS = [
  {
    id: 1,
    name: '晨光机场',
    source: 'url',
    node_count: AIRPORT_NODES.length,
    groups: [],
    last_fetched_at: NOW - 600,
  },
  {
    id: 2,
    name: 'backup.yaml',
    source: 'file',
    node_count: BACKUP_NODES.length,
    groups: [],
    last_fetched_at: NOW - 3 * 86_400,
  },
]

function instance(name: string, change: object = {}) {
  return {
    name,
    domain: `${name}.example.com`,
    online: true,
    is_master: false,
    is_local: false,
    status: 'ready',
    applied: 18,
    ...change,
  }
}

const READY_CLUSTER = {
  local_enabled: true,
  nodes: [
    instance('us01', { is_master: true, is_local: true }),
    instance('hk01'),
    instance('jp01'),
    instance('sg01'),
  ],
}
const FAILED_CLUSTER = {
  local_enabled: true,
  nodes: [
    ...READY_CLUSTER.nodes.slice(0, 3),
    instance('sg01', {
      status: 'failed',
      applied: 0,
      reason: { code: 'port_in_use', port: 9090 },
    }),
    instance('old01', { online: false, status: 'unavailable', applied: 0 }),
  ],
}
const DISABLED_CLUSTER = {
  local_enabled: false,
  nodes: READY_CLUSTER.nodes.map((item) => ({
    ...item,
    status: 'disabled',
    applied: 0,
  })),
}

function plan(name: string, kind: string, members: number, change = {}) {
  return {
    name,
    source_name: name,
    type: kind,
    kind,
    members,
    exists: false,
    renamed: false,
    selected: true,
    bound: false,
    ...change,
  }
}

const IMPORT_PREVIEW = {
  nodes: 26,
  unsupported: [
    {
      name: '美国 1',
      type: 'tuic',
      reason: 'This node disabled certificate verification',
    },
  ],
  group_plan: [
    plan('节点选择', 'select', 14, { exists: true }),
    plan('自动选择', 'url-test', 11),
    plan('晨光机场 / 流媒体', 'select', 11, {
      source_name: '流媒体',
      renamed: true,
    }),
    plan('故障转移', 'fallback', 3),
    plan('负载均衡', 'load-balance', 2),
  ],
  unsupported_groups: [
    { name: '链式代理', reason: 'Unsupported proxy group type' },
  ],
  catalog: {
    nodes: [
      ['美国家宽落地', '流媒体'],
      ['英国家宽落地', '香港 1'],
    ].map(([name, front]) => ({
      name,
      type: 'socks5',
      supported: true,
      groups: [],
      mihomo_enabled: false,
      dialer_proxy: front,
    })),
    groups: [],
    providers: [
      {
        name: '家宽节点',
        type: 'file',
        override_dialer_proxy: '香港 1',
        need_upload: true,
        nodes: 0,
        skipped:
          'The provider is a local file; import that file as its own subscription',
      },
    ],
  },
}

/** What the stubbed server holds. A test changes it and reloads the page. */
interface Server {
  /** Answers the list request with a server error. */
  broken: '' | 'proxies' | 'nodes'
  proxies: object[]
  subscriptions: object[]
  cluster: typeof READY_CLUSTER
}

/** Only the server behind the page is replaced: every state needs data that a
 * real engine or a real provider would have to produce first. */
async function serveProxyPage(page: Page): Promise<Server> {
  const server: Server = {
    broken: '',
    proxies: PROXIES,
    subscriptions: SUBSCRIPTIONS,
    cluster: READY_CLUSTER,
  }
  const listOf = (items: readonly object[]) => ({
    items,
    total: items.length,
    page: 1,
    page_size: 100,
  })
  await page.route(
    (url) => url.pathname.startsWith('/api/proxy/'),
    async (route) => {
      const url = new URL(route.request().url())
      const path = url.pathname.replace('/api/proxy/', '')
      const answer = (data: unknown) =>
        route.fulfill({ json: { success: true, message: '', data } })
      const fail = () =>
        route.fulfill({
          status: 500,
          json: { success: false, message: 'Proxy storage is unavailable' },
        })
      const nodes = path.match(/^subscriptions\/(\d+)\/nodes$/)
      const tested = path.match(/^(\d+)\/(test|quality)$/)
      if (path === '') {
        await (server.broken === 'proxies'
          ? fail()
          : answer(listOf(server.proxies)))
      } else if (path === 'subscriptions') {
        await answer(listOf(server.subscriptions))
      } else if (nodes && server.broken === 'nodes') {
        await fail()
      } else if (nodes) {
        const groups = url.searchParams.get('kind') === 'group'
        const airport = groups ? AIRPORT_GROUPS : AIRPORT_NODES
        const backup = groups ? [] : BACKUP_NODES
        await answer(listOf(nodes[1] === '1' ? airport : backup))
      } else if (path === 'mihomo') {
        await answer({
          controller_url: server.cluster.local_enabled
            ? 'http://127.0.0.1:9090'
            : '',
          listen_host: '127.0.0.1',
          port_base: 17_890,
          secret_configured: false,
        })
      } else if (path === 'cluster') {
        await answer(server.cluster)
      } else if (path === 'egress/groups') {
        await answer(listOf(EXIT_GROUPS))
      } else if (path === 'egress/endpoints') {
        await answer(listOf([]))
      } else if (path === 'subscriptions/import') {
        await answer(IMPORT_PREVIEW)
      } else if (path === 'nodes/batch-enable') {
        const { ids } = route.request().postDataJSON() as { ids: number[] }
        const refused = ids.slice(-1)
        await answer({
          succeeded: ids.length - refused.length,
          failed: refused.length,
          items: [],
          failures: refused.map((id) => ({
            id,
            reason: 'The front node or group is not usable',
          })),
        })
      } else if (tested?.[2] === 'test') {
        const failure = TEST_FAILURES[Number(tested[1])]
        await answer({
          success: !failure,
          failure_class: failure,
          latency_ms: failure ? 0 : 90 + Number(tested[1]),
          exit_ip: failure ? '' : '203.0.113.200',
          country: failure ? '' : 'Hong Kong',
          checked_at: NOW,
        })
      } else if (tested) {
        await answer({
          proxy_id: Number(tested[1]),
          exit_ip: '203.0.113.200',
          country: 'Hong Kong',
          score: 85,
          grade: 'B',
          passed_count: 3,
          warn_count: 0,
          failed_count: 1,
          challenge_count: 0,
          checked_at: NOW,
          items: ['openai', 'anthropic', 'gemini', 'grok'].map(
            (target, index) => ({
              target,
              status: index === 3 ? 'fail' : 'pass',
              http_status: index === 3 ? 403 : 401,
              latency_ms: 180 + index,
            })
          ),
        })
      } else {
        await route.fallback()
      }
    }
  )
  return server
}

/** The app repeats a failed read four times, about 15 seconds, before it says so. */
const RETRIED_LOAD = 30_000
const PHONE = { width: 390, height: 844 }
const DESKTOP = { width: 1440, height: 900 }

/** A screenshot of what the screen shows. Lists get a second one on phones,
 * high enough to see several rows. */
async function capture(
  page: Page,
  testInfo: TestInfo,
  name: string,
  list = false
): Promise<void> {
  const size = page.viewportSize() ?? DESKTOP
  await expectNoSidewaysScroll(page)
  const attach = async (suffix: string) =>
    testInfo.attach(`${name}-${size.width}${suffix}`, {
      body: await page.screenshot({ animations: 'disabled' }),
      contentType: 'image/png',
    })
  await attach('')
  if (list && size.width === PHONE.width) {
    await page.setViewportSize({ width: size.width, height: 1800 })
    await attach('-tall')
    await page.setViewportSize(size)
  }
}

/** Two lines at most, so a list keeps one row height whatever it holds, and
 * the columns fit the table. */
async function expectEvenRows(page: Page): Promise<void> {
  const table = page.getByRole('table')
  const heights = await table
    .locator('tbody tr')
    .evaluateAll((rows) =>
      rows.map((row) => Math.round(row.getBoundingClientRect().height))
    )
  expect(heights.length).toBeGreaterThan(0)
  expect(Math.max(...heights) - Math.min(...heights)).toBeLessThanOrEqual(2)
  expect(Math.max(...heights)).toBeLessThanOrEqual(64)
  const overflow = await table.evaluate((element) => {
    const frame = element.parentElement ?? element
    return frame.scrollWidth - frame.clientWidth
  })
  expect(overflow).toBeLessThanOrEqual(0)
}

function details(page: Page, name: string): Locator {
  return page.getByRole('button', { name: `Details ${name}`, exact: true })
}

for (const size of [DESKTOP, PHONE]) {
  const wide = size.width === DESKTOP.width

  test(`proxies at ${size.width}px: list, selection, test all, details, empty and failed`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize(size)
    await loginAsRoot(page)
    const server = await serveProxyPage(page)
    await page.goto('/proxies')

    await expect(details(page, '香港家宽')).toBeVisible()
    await expect(proxyTab(page, 'Proxies')).toContainText(
      String(PROXIES.length)
    )
    await expect(
      page.getByRole('button', { name: 'Retry London', exact: true })
    ).toBeVisible()
    if (wide) await expectEvenRows(page)
    await capture(page, testInfo, 'proxies', true)

    // Selecting rows swaps the filters for the actions, in the same place.
    const filters = page.getByRole('region', {
      name: 'Proxy filters',
      exact: true,
    })
    const before = await filters.boundingBox()
    for (const name of ['Frankfurt', 'London']) {
      await page
        .getByRole('checkbox', { name: `Select proxy ${name}`, exact: true })
        .click()
    }
    await expect(
      filters.getByRole('button', {
        name: 'Export selected proxies',
        exact: true,
      })
    ).toBeVisible()
    if (wide) {
      expect((await filters.boundingBox())?.height).toBe(before?.height)
    }
    await capture(page, testInfo, 'proxies-selected')
    await page
      .getByRole('button', { name: 'Clear selection', exact: true })
      .click()

    // Every result lands in its own row; nothing opens a dialog.
    await page.getByRole('button', { name: 'Test all', exact: true }).click()
    await expect(
      page.getByText('Test all finished: 5 passed, 2 failed')
    ).toBeVisible()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    await capture(page, testInfo, 'proxies-tested')

    await details(page, '香港家宽').click()
    const dialog = page.getByRole('dialog', {
      name: 'Proxy details',
      exact: true,
    })
    await dialog.getByRole('button', { name: 'Run check', exact: true }).click()
    await expect(dialog.getByText('anthropic', { exact: true })).toBeVisible()
    await capture(page, testInfo, 'proxy-details')
    await page.keyboard.press('Escape')

    server.proxies = []
    await page.reload()
    await expect(page.getByText('No proxies found')).toBeVisible()
    await capture(page, testInfo, 'proxies-empty')

    server.broken = 'proxies'
    await page.reload()
    await expect(page.getByText('Failed to load proxies')).toBeVisible({
      timeout: RETRIED_LOAD,
    })
    await capture(page, testInfo, 'proxies-failed')
  })

  test(`subscription nodes at ${size.width}px: list, batch result, groups, engine off or failed, empty`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize(size)
    await loginAsRoot(page)
    const server = await serveProxyPage(page)
    const open = async () => {
      await page.goto('/proxies')
      await proxyTab(page, 'Subscription nodes').click()
    }
    await open()

    await expect(details(page, '香港 1')).toBeVisible()
    await expect(page.getByText('Ready 4 / 4')).toBeVisible()
    await expect(
      page.getByText('Via group 流媒体 (current 香港 2)', { exact: true })
    ).toBeVisible()
    if (wide) await expectEvenRows(page)
    await capture(page, testInfo, 'nodes', true)

    // A node that is refused keeps its reason next to a retry.
    for (const name of ['日本 1', '日本 2', '日本 3']) {
      await page
        .getByRole('checkbox', { name: `Select node ${name}`, exact: true })
        .click()
    }
    const enable = page.getByRole('button', {
      name: 'Enable selected',
      exact: true,
    })
    await expect(enable).toBeEnabled()
    await capture(page, testInfo, 'nodes-selected')
    await enable.click()
    await expect(page.getByText('Completed 2 of 3')).toBeVisible()
    await expect(
      page.getByText('日本 3: The front node or group is not usable')
    ).toBeVisible()
    await capture(page, testInfo, 'nodes-batch-failed')

    // The same place filters by status, for example down to the failures.
    await page
      .getByRole('button', { name: 'Show failures', exact: true })
      .click()
    await expect(page.getByRole('button', { name: /^Details / })).toHaveText([
      '新加坡 2',
    ])
    await capture(page, testInfo, 'nodes-filtered')

    await page.getByRole('button', { name: 'Groups', exact: true }).click()
    const card = page.getByRole('article', { name: '节点选择', exact: true })
    await card.getByRole('button', { name: '14 members', exact: true }).click()
    await expect(
      card.getByRole('button', { name: /^自动选择/ })
    ).toHaveAttribute('aria-pressed', 'true')
    await capture(page, testInfo, 'groups', true)

    server.cluster = FAILED_CLUSTER
    await open()
    await expect(
      page.getByRole('region', { name: 'Engine status', exact: true })
    ).toContainText('Engine port is already in use')
    await capture(page, testInfo, 'engine-failed')

    server.cluster = DISABLED_CLUSTER
    await open()
    await expect(
      page
        .getByRole('region', { name: 'Engine status', exact: true })
        .getByRole('button', { name: 'Enable', exact: true })
    ).toBeVisible()
    await expect(
      page.getByRole('switch', { name: 'Enable 日本 1', exact: true })
    ).toBeDisabled()
    await capture(page, testInfo, 'engine-off')

    server.broken = 'nodes'
    await open()
    await expect(page.getByText('Failed to load nodes')).toBeVisible({
      timeout: RETRIED_LOAD,
    })
    await capture(page, testInfo, 'nodes-failed')

    server.broken = ''
    server.subscriptions = []
    await open()
    await expect(page.getByText('No node subscriptions found')).toBeVisible()
    await capture(page, testInfo, 'nodes-empty')
  })

  test(`proxy dialogs at ${size.width}px: import steps, node details, engine settings`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize(size)
    await loginAsRoot(page)
    const server = await serveProxyPage(page)
    await page.goto('/proxies')
    await proxyTab(page, 'Subscription nodes').click()
    await expect(details(page, '香港 1')).toBeVisible()

    const importer = await openSubscriptionImport(page)
    await importer.getByLabel('Name', { exact: true }).fill('晨光机场')
    await importer
      .getByLabel('Paste subscription YAML', { exact: true })
      .fill('proxies: []')
    await capture(page, testInfo, 'import-source')
    await importer.getByRole('button', { name: 'Next', exact: true }).click()
    await expect(importer.getByText('26 nodes will be imported')).toBeVisible()
    await capture(page, testInfo, 'import-preview')
    await page.keyboard.press('Escape')
    await expect(importer).toHaveCount(0)

    await details(page, '美国家宽落地').click()
    const nodeDialog = page.getByRole('dialog', {
      name: '美国家宽落地',
      exact: true,
    })
    await expect(
      nodeDialog.getByText('Via group 流媒体 (current 香港 2)')
    ).toBeVisible()
    await capture(page, testInfo, 'node-details')
    await page.keyboard.press('Escape')
    await expect(nodeDialog).toHaveCount(0)

    server.cluster = FAILED_CLUSTER
    await page.reload()
    const settings = await openEngineSettings(page)
    await expect(settings.getByText('Ready 3 / 5')).toBeVisible()
    await capture(page, testInfo, 'engine-settings')
    await settings
      .getByRole('tab', { name: 'External engine', exact: true })
      .click()
    await expect(
      settings.getByLabel('Controller URL', { exact: true })
    ).toBeVisible()
    await capture(page, testInfo, 'engine-external')
  })
}
