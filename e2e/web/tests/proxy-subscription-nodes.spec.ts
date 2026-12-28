import { randomUUID } from 'node:crypto'

import {
  expect,
  test,
  type Locator,
  type Page,
  type TestInfo,
} from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'
import { expectNoSidewaysScroll } from './helpers/page-states'
import {
  chooseSubscription,
  openSubscriptionImport,
  proxyTab,
} from './helpers/proxies'

interface ProxyClusterView {
  local_enabled: boolean
  nodes: { name: string; status: string }[]
}

interface EgressGroupView {
  id: string
  name: string
  source_subscription_id?: string
}

async function setClusterEngine(page: Page, enabled: boolean): Promise<void> {
  const response = await apiRequest(page, '/api/proxy/cluster/mihomo', {
    method: 'PUT',
    data: { enabled },
  })
  if (!response.data) throw new Error('Cluster engine switch was rejected')
}

async function openSubscriptionNodes(page: Page): Promise<void> {
  await page.goto('/proxies')
  await proxyTab(page, 'Subscription nodes').click()
}

/** Fills in the first step of an import and leaves its preview open. */
async function previewImport(
  page: Page,
  name: string,
  yaml: string
): Promise<Locator> {
  const importer = await openSubscriptionImport(page)
  await importer.getByLabel('Name', { exact: true }).fill(name)
  await importer
    .getByLabel('Paste subscription YAML', { exact: true })
    .fill(yaml)
  await importer.getByRole('button', { name: 'Next', exact: true }).click()
  await expect(
    importer.getByRole('button', { name: 'Import', exact: true })
  ).toBeVisible()
  return importer
}

/** Imports what the preview shows and returns the answer of the server. */
async function confirmImport(page: Page, importer: Locator) {
  const imported = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === '/api/proxy/subscriptions/import' &&
      response.request().method() === 'POST' &&
      !(response.request().postDataJSON() as { preview?: boolean }).preview
  )
  await importer.getByRole('button', { name: 'Import', exact: true }).click()
  const response = await imported
  expect(response.ok()).toBe(true)
  const body = (await response.json()) as {
    data: { subscription_id: number; groups_created: number }
  }
  await expect(importer).toHaveCount(0)
  return body.data
}

function groupCard(page: Page, name: string): Locator {
  return page.getByRole('article', { name, exact: true })
}

async function attachScreenshot(page: Page, testInfo: TestInfo, name: string) {
  await testInfo.attach(name, {
    body: await page.screenshot({ animations: 'disabled' }),
    contentType: 'image/png',
  })
}

for (const width of [1440, 390]) {
  test(`subscription chains and providers ${width}: preview, group switch reaches the landing node and persists`, async ({
    page,
  }, testInfo) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const suffix = randomUUID().slice(0, 6)
    const subscriptionName = `synthetic-chain-${width}-${suffix}`
    const frontA = `Front A ${suffix}`
    const frontB = `Front B ${suffix}`
    const landing = `Landing ${suffix}`
    const direct = `Direct ${suffix}`
    const frontGroup = `Front Group ${suffix}`
    const speedGroup = `Speed Group ${suffix}`
    const provider = `Provider ${suffix}`

    // Synthetic fixture: example.com hosts and documentation TEST-NET-1
    // addresses only. The landing node dials through a manual group, and the
    // provider puts a front before every node it holds.
    const yaml = [
      'proxy-providers:',
      `  ${provider}:`,
      '    type: file',
      '    path: ./provider.yaml',
      '    override:',
      `      dialer-proxy: ${frontA}`,
      'proxies:',
      `  - {name: "${frontA}", type: ss, server: front-a.example.com, port: 443, cipher: aes-256-gcm, password: synthetic-node-only}`,
      `  - {name: "${frontB}", type: ss, server: front-b.example.com, port: 443, cipher: aes-256-gcm, password: synthetic-node-only}`,
      `  - {name: "${landing}", type: ss, server: 192.0.2.10, port: 443, cipher: aes-256-gcm, password: synthetic-node-only, dialer-proxy: "${frontGroup}"}`,
      `  - {name: "${direct}", type: ss, server: 192.0.2.11, port: 443, cipher: aes-256-gcm, password: synthetic-node-only}`,
      'proxy-groups:',
      `  - {name: "${frontGroup}", type: select, proxies: ["${frontA}", "${frontB}"]}`,
      `  - {name: "${speedGroup}", type: url-test, proxies: ["${frontA}", "${direct}"], url: http://example.com/generate_204, interval: 300}`,
    ].join('\n')

    await openSubscriptionNodes(page)
    const importer = await previewImport(page, subscriptionName, yaml)

    // The preview names the chain through the front, the provider with its
    // front and why it was skipped, and the members of every group.
    await expect(importer.getByText('4 nodes will be imported')).toBeVisible()
    await expect(importer.getByText('Chains via front: 1')).toBeVisible()
    await expect(
      importer.getByText(`${landing} (ss): Via ${frontGroup}`)
    ).toBeVisible()
    await expect(
      importer.getByRole('heading', { name: 'Providers', exact: true })
    ).toBeVisible()
    await expect(
      importer.getByText(`${provider} (file): Via ${frontA}`)
    ).toBeVisible()
    await expect(
      importer.getByText(
        'The provider is a local file; import that file as its own subscription'
      )
    ).toBeVisible()
    for (const group of [frontGroup, speedGroup]) {
      const create = page.getByRole('checkbox', {
        name: `Create group ${group}`,
        exact: true,
      })
      await expect(create).toBeChecked()
      await expect(
        importer.getByRole('listitem').filter({ has: create })
      ).toContainText('2 members')
    }
    await attachScreenshot(page, testInfo, `chain-import-preview-${width}`)
    await confirmImport(page, importer)

    // Nobody picked a member yet, so the first one of the group is in use.
    await chooseSubscription(page, subscriptionName)
    const landingChain = (front: string) =>
      page.getByText(`Via group ${frontGroup} (current ${front})`, {
        exact: true,
      })
    await expect(landingChain(frontA)).toBeVisible()
    await attachScreenshot(page, testInfo, `chain-nodes-${width}`)

    await page.getByRole('button', { name: 'Groups', exact: true }).click()
    const card = groupCard(page, frontGroup)
    await expect(card.getByText('Manual selection')).toBeVisible()
    await expect(card.getByTitle(frontA, { exact: true })).toContainText(
      'Current selection'
    )
    const speedCard = groupCard(page, speedGroup)
    await expect(speedCard.getByText('Automatic speed test')).toBeVisible()
    await expect(
      speedCard.getByRole('button', { name: '2 members', exact: true })
    ).toBeVisible()

    // Picking a member switches the group; nothing else has to be saved.
    await card.getByRole('button', { name: '2 members', exact: true }).click()
    const pick = card.getByRole('button', { name: frontB, exact: true })
    await expect(
      card.getByRole('button', { name: frontA, exact: true })
    ).toHaveAttribute('aria-pressed', 'true')
    await expect(pick).toHaveAttribute('aria-pressed', 'false')
    await pick.click()
    await expect(pick).toHaveAttribute('aria-pressed', 'true')
    await expect(card.getByTitle(frontB, { exact: true })).toContainText(
      'Current selection'
    )
    await attachScreenshot(page, testInfo, `chain-groups-${width}`)

    // The landing node follows its group, also after a reload.
    await page.getByRole('button', { name: 'Nodes', exact: true }).click()
    await expect(landingChain(frontB)).toBeVisible()
    await openSubscriptionNodes(page)
    await chooseSubscription(page, subscriptionName)
    await expect(landingChain(frontB)).toBeVisible()
    await expect(page.locator('body')).not.toContainText('synthetic-node-only')
    await expectNoSidewaysScroll(page)
  })
}

for (const width of [1440, 390]) {
  test(`subscription nodes ${width}: import with groups, preview, enable all, channel group, sort persists`, async ({
    page,
  }, testInfo) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const suffix = randomUUID().slice(0, 6)
    const subscriptionName = `synthetic-sub-${width}-${suffix}`
    const nodeOne = `HK 1 ${suffix}`
    const nodeTen = `HK 10 ${suffix}`
    const groupName = `Streaming ${suffix}`
    const channelName = `sub-group-channel-${width}-${suffix}`

    const cluster = await apiRequest<ProxyClusterView>(
      page,
      '/api/proxy/cluster'
    )
    const wasEnabled = cluster.data?.local_enabled ?? false
    if (!wasEnabled) await setClusterEngine(page, true)

    let channelId = 0
    try {
      const yaml = [
        'proxies:',
        `  - {name: "${nodeOne}", type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node-only}`,
        `  - {name: "${nodeTen}", type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node-only}`,
        'proxy-groups:',
        `  - {name: "${groupName}", type: select, proxies: ["${nodeOne}", "${nodeTen}"]}`,
      ].join('\n')
      await openSubscriptionNodes(page)
      const importer = await previewImport(page, subscriptionName, yaml)
      await expect(importer.getByText('2 nodes will be imported')).toBeVisible()
      await expect(importer.getByText('Groups to create or sync')).toBeVisible()
      await expect(
        importer.getByRole('checkbox', { name: `Create group ${groupName}` })
      ).toBeChecked()
      await expect(
        importer.getByRole('checkbox', {
          name: 'Enable all supported nodes after import',
        })
      ).toBeChecked()

      // The dialog closes with the import; the page then enables the nodes and
      // shows how far it is and how it ended.
      const batchEnabled = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
            '/api/proxy/nodes/batch-enable' &&
          response.request().method() === 'POST'
      )
      const imported = await confirmImport(page, importer)
      expect(imported.groups_created).toBeGreaterThanOrEqual(1)
      const batchResponse = await batchEnabled
      expect(batchResponse.ok()).toBe(true)
      const batchBody = (await batchResponse.json()) as {
        data: { succeeded: number; failures: { id: number; reason: string }[] }
      }
      expect(batchBody.data.succeeded).toBe(2)
      expect(batchBody.data.failures).toEqual([])
      await expect(page.getByText('Completed 2 of 2')).toBeVisible()

      await chooseSubscription(page, subscriptionName)
      const nodeNames = page.getByRole('button', { name: /^Details / })
      await expect(nodeNames).toHaveText([nodeOne, nodeTen])
      for (const name of [nodeOne, nodeTen]) {
        await expect(
          page.getByRole('switch', { name: `Disable ${name}`, exact: true })
        ).toBeChecked()
      }
      await expect(page.locator('body')).not.toContainText(
        'synthetic-node-only'
      )
      // The internal port stays out of the list; the details have it.
      await expect(page.locator('body')).not.toContainText('17890')
      await attachScreenshot(page, testInfo, `imported-nodes-${width}`)

      // The chosen order is still there after a reload.
      const sort = page.getByRole('combobox', { name: 'Sort', exact: true })
      await expect(sort).toContainText('Sort: Name')
      await sort.click()
      await page
        .getByRole('option', { name: 'Sort: Latency', exact: true })
        .click()
      await expect(sort).toContainText('Sort: Latency')
      await openSubscriptionNodes(page)
      await expect(sort).toContainText('Sort: Latency')
      await chooseSubscription(page, subscriptionName)

      // A group is enabled as one exit of its own, and stays enabled.
      await page.getByRole('button', { name: 'Groups', exact: true }).click()
      const card = groupCard(page, groupName)
      await card
        .getByRole('switch', { name: `Enable ${groupName}`, exact: true })
        .click()
      await expect(
        card.getByRole('switch', { name: `Disable ${groupName}`, exact: true })
      ).toBeChecked()
      await attachScreenshot(page, testInfo, `enabled-group-${width}`)
      await expectNoSidewaysScroll(page)

      // The synced group is selectable as a channel egress group.
      const groups = await apiRequest<{ items: EgressGroupView[] }>(
        page,
        '/api/proxy/egress/groups',
        { params: { p: 1, page_size: 100 } }
      )
      const group = groups.data?.items?.find(
        (item) =>
          item.name === groupName &&
          item.source_subscription_id === String(imported.subscription_id)
      )
      expect(group).toBeTruthy()

      const created = await apiRequest<{ ids: number[] }>(
        page,
        '/api/channel/',
        {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name: channelName,
              type: 1,
              status: 1,
              key: 'subscription-group-fixture-key',
              models: 'gpt-4o-mini',
              group: 'default',
              base_url: 'https://upstream.example.test',
            },
          },
        }
      )
      channelId = created.data?.ids?.[0] ?? 0
      await page.goto(`/channels/?filter=${channelName}`)
      const row = page.locator(`[data-sortable-id="channel:${channelId}"]`)
      await expect(row).toBeVisible()
      await row.getByRole('button', { name: 'Edit', exact: true }).click()
      const editor = page.getByRole('dialog', {
        name: 'Edit Channel',
        exact: true,
      })
      await editor.getByRole('tab', { name: /Other Settings/ }).click()
      await editor.getByRole('combobox', { name: 'Egress node policy' }).click()
      await page
        .getByRole('option', { name: 'Avoid selected nodes or groups' })
        .click()
      await editor
        .getByRole('combobox', {
          name: 'Egress nodes or region groups',
          exact: true,
        })
        .click()
      const candidate = page
        .getByRole('option', { name: new RegExp(groupName) })
        .first()
      await expect(candidate).toBeVisible()
      await candidate.click()
      await page.keyboard.press('Escape')
      await editor
        .getByRole('button', { name: 'Update Channel', exact: true })
        .click()
      await expect(editor).toHaveCount(0)
      const stored = await apiRequest<{ setting: string }>(
        page,
        `/api/channel/${channelId}`
      )
      expect(JSON.parse(stored.data?.setting ?? '{}')).toMatchObject({
        egress_node_mode: 'exclude',
        egress_node_refs: [`group:${group?.id}`],
      })
    } finally {
      if (channelId > 0) {
        await apiRequest(page, `/api/channel/${channelId}`, {
          method: 'DELETE',
        }).catch(() => undefined)
      }
      if (!wasEnabled) {
        await setClusterEngine(page, false).catch(() => undefined)
      }
    }
  })
}
