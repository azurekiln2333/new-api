import { randomUUID } from 'node:crypto'

import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const rootPassword = process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!'

interface ProxyClusterView {
  local_enabled: boolean
  nodes: { name: string; status: string }[]
}

interface EgressGroupView {
  id: string
  name: string
  source_subscription_id?: string
}

async function securityProof(
  page: Page,
  action: string,
  ids: number[]
): Promise<string> {
  const response = await apiRequest<{ proof_token: string }>(
    page,
    '/api/verify',
    {
      method: 'POST',
      data: {
        method: 'password',
        password: rootPassword,
        scope: 'proxy.manage',
        context: { action, ids },
      },
    }
  )
  if (!response.data?.proof_token) {
    throw new Error(
      `Proxy management verification did not issue a proof for ${action}`
    )
  }
  return response.data.proof_token
}

async function answerVerification(page: Page): Promise<void> {
  const dialog = page.getByRole('dialog', {
    name: 'Security verification',
    exact: true,
  })
  await expect(dialog).toBeVisible()
  await dialog
    .getByLabel('Password', { exact: true })
    .and(page.locator('input'))
    .fill(rootPassword)
  await expect(
    dialog.getByRole('button', { name: 'Verify', exact: true })
  ).toBeEnabled()
  await dialog.getByRole('button', { name: 'Verify', exact: true }).click()
  await expect(dialog).toHaveCount(0)
}

async function setClusterEngine(page: Page, enabled: boolean): Promise<void> {
  const proof = await securityProof(page, 'mihomo_deploy', [])
  const response = await apiRequest(page, '/api/proxy/cluster/mihomo', {
    method: 'PUT',
    headers: { 'X-Security-Proof': proof },
    data: { enabled },
  })
  if (!response.data) throw new Error('Cluster engine switch was rejected')
}

/** The card of one subscription group in the open Groups view. */
function groupCard(page: Page, name: string) {
  return page
    .locator('article')
    .filter({ has: page.getByText(name, { exact: true }) })
    .filter({ hasText: 'Current selection:' })
}

for (const width of [1440, 390]) {
  test(`subscription chains and providers ${width}: preview, group switch persists and full-page screenshot`, async ({
    page,
  }, testInfo) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const suffix = randomUUID().slice(0, 6)
    const subscriptionName = `synthetic-chain-${width}-${suffix}`
    const frontNode = `Front ${suffix}`
    const landingNode = `Landing ${suffix}`
    const directNode = `Direct ${suffix}`
    const selectGroup = `Select Group ${suffix}`
    const testGroup = `Test Group ${suffix}`
    const providerName = `Provider ${suffix}`

    await page.goto('/proxies')
    await page.getByRole('tab', { name: 'Subscriptions', exact: true }).click()
    await page
      .getByRole('button', { name: 'Import node subscription', exact: true })
      .click()
    const importer = page.getByRole('dialog', {
      name: 'Import node subscription',
      exact: true,
    })
    await expect(importer).toBeVisible()
    await importer.getByLabel('Name', { exact: true }).fill(subscriptionName)

    // Synthetic fixture: example.com hosts and documentation TEST-NET-1
    // addresses only. The select group chains a landing node through a front
    // node; the url-test group carries a provider with an override dialer.
    const yaml = [
      'proxy-providers:',
      `  ${providerName}:`,
      '    type: file',
      '    path: ./provider.yaml',
      '    override:',
      `      dialer-proxy: ${frontNode}`,
      'proxies:',
      `  - {name: "${frontNode}", type: ss, server: front.example.com, port: 443, cipher: aes-256-gcm, password: synthetic-node-only}`,
      `  - {name: "${landingNode}", type: ss, server: 192.0.2.10, port: 443, cipher: aes-256-gcm, password: synthetic-node-only, dialer-proxy: "${selectGroup}"}`,
      `  - {name: "${directNode}", type: ss, server: 192.0.2.11, port: 443, cipher: aes-256-gcm, password: synthetic-node-only}`,
      'proxy-groups:',
      `  - {name: "${selectGroup}", type: select, proxies: ["${frontNode}", "${landingNode}"]}`,
      `  - {name: "${testGroup}", type: url-test, proxies: ["${frontNode}", "${directNode}"], url: http://example.com/generate_204, interval: 300}`,
    ].join('\n')
    await importer
      .getByLabel('Paste subscription YAML', { exact: true })
      .fill(yaml)

    // Preview shows the chain via front and the provider with its dialer.
    await expect(importer.getByText('3 nodes will be imported')).toBeVisible()
    await expect(importer.getByText('Chains via front: 1')).toBeVisible()
    await expect(
      importer.getByText(
        new RegExp(`${landingNode} \\(ss\\): Via ${selectGroup}`)
      )
    ).toBeVisible()
    await expect(importer.getByText('Providers')).toBeVisible()
    await expect(
      importer.getByText(
        new RegExp(`${providerName} \\(file\\): Via ${frontNode}`)
      )
    ).toBeVisible()
    await expect(
      importer.getByText(
        'The provider is a local file; import that file as its own subscription'
      )
    ).toBeVisible()
    const selectPlanItem = importer
      .locator('li')
      .filter({ hasText: selectGroup })
      .filter({ hasText: '2 members' })
    await expect(selectPlanItem).toHaveCount(1)
    const testPlanItem = importer
      .locator('li')
      .filter({ hasText: testGroup })
      .filter({ hasText: '2 members' })
    await expect(testPlanItem).toHaveCount(1)

    const imported = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname ===
          '/api/proxy/subscriptions/import' &&
        response.request().method() === 'POST' &&
        !(response.request().postDataJSON() as { preview?: boolean }).preview
    )
    await importer.getByRole('button', { name: 'Import', exact: true }).click()
    await answerVerification(page)
    const importedResponse = await imported
    expect(importedResponse.ok()).toBe(true)
    await expect(importer).toHaveCount(0)

    // Open the subscription and its groups; switch the select group's member
    // and confirm the choice survives a reload.
    const openGroups = async () => {
      await page.reload()
      await page
        .getByRole('tab', { name: 'Subscriptions', exact: true })
        .click()
      await page
        .getByRole('button', {
          name: `View nodes ${subscriptionName}`,
          exact: true,
        })
        .click()
      await expect(
        page.getByText(landingNode, { exact: true }).first()
      ).toBeVisible()
      await page.getByRole('button', { name: 'Groups' }).click()
    }
    await openGroups()
    const selectCard = groupCard(page, selectGroup)
    await expect(selectCard).toBeVisible()
    await expect(selectCard.getByText(/Current selection:/)).toBeVisible()
    await selectCard.getByRole('button', { name: 'Members' }).click()
    await expect(
      selectCard.getByRole('button', { name: frontNode, exact: true })
    ).toBeVisible()
    await expect(
      selectCard.getByRole('button', { name: landingNode, exact: true })
    ).toBeVisible()
    await selectCard.getByRole('button', { name: 'Members' }).click()
    await selectCard.getByRole('button', { name: 'Choose' }).click()
    const menuItem = page.getByRole('menuitem', { name: landingNode })
    await expect(menuItem).toBeVisible()
    await menuItem.click()
    await expect(selectCard.getByText(/Current selection:/)).toContainText(
      landingNode
    )

    await openGroups()
    const reopenedCard = groupCard(page, selectGroup)
    await expect(reopenedCard.getByText(/Current selection:/)).toContainText(
      landingNode
    )
    await expect(
      reopenedCard.getByRole('button', { name: 'Members' })
    ).toBeVisible()

    // Full-page screenshot per viewport; 390 must not scroll sideways.
    await page.screenshot({
      path: testInfo.outputPath(`proxy-subscription-chains-${width}.png`),
      fullPage: true,
    })
    if (width === 390) {
      await expect
        .poll(() =>
          page.evaluate(
            () => document.documentElement.scrollWidth <= window.innerWidth
          )
        )
        .toBe(true)
    }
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
      await page.goto('/proxies')
      await page
        .getByRole('tab', { name: 'Subscriptions', exact: true })
        .click()
      await page
        .getByRole('button', { name: 'Import node subscription', exact: true })
        .click()
      const importer = page.getByRole('dialog', {
        name: 'Import node subscription',
        exact: true,
      })
      await expect(importer).toBeVisible()
      await importer.getByLabel('Name', { exact: true }).fill(subscriptionName)
      const yaml = [
        'proxies:',
        `  - {name: "${nodeOne}", type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node-only}`,
        `  - {name: "${nodeTen}", type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node-only}`,
        'proxy-groups:',
        `  - {name: "${groupName}", type: select, proxies: ["${nodeOne}", "${nodeTen}"]}`,
      ].join('\n')
      await importer
        .getByLabel('Paste subscription YAML', { exact: true })
        .fill(yaml)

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

      const imported = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
            '/api/proxy/subscriptions/import' &&
          response.request().method() === 'POST' &&
          !(response.request().postDataJSON() as { preview?: boolean }).preview
      )
      const batchEnabled = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
            '/api/proxy/nodes/batch-enable' &&
          response.request().method() === 'POST'
      )
      await importer
        .getByRole('button', { name: 'Import', exact: true })
        .click()
      await answerVerification(page)
      const importedResponse = await imported
      expect(importedResponse.ok()).toBe(true)
      const importedBody = (await importedResponse.json()) as {
        data: { subscription_id: number; groups_created: number }
      }
      expect(importedBody.data.groups_created).toBeGreaterThanOrEqual(1)
      const batchResponse = await batchEnabled
      expect(batchResponse.ok()).toBe(true)
      const batchBody = (await batchResponse.json()) as {
        data: { succeeded: number; failures: { id: number; reason: string }[] }
      }
      expect(batchBody.data.succeeded).toBeGreaterThanOrEqual(2)
      expect(batchBody.data.failures).toEqual([])
      await expect(importer).toHaveCount(0)

      await page.reload()
      await page
        .getByRole('tab', { name: 'Subscriptions', exact: true })
        .click()
      await page
        .getByRole('button', {
          name: `View nodes ${subscriptionName}`,
          exact: true,
        })
        .click()
      await expect(
        page.getByText(nodeOne, { exact: true }).first()
      ).toBeVisible()
      await expect(
        page.getByText(nodeTen, { exact: true }).first()
      ).toBeVisible()
      await expect(
        page.getByText(groupName, { exact: true }).first()
      ).toBeVisible()
      await expect(page.locator('body')).not.toContainText(
        'synthetic-node-only'
      )
      // Internal port stays out of the node list; it lives in the details dialog.
      await expect(page.locator('body')).not.toContainText('17890')

      // Sorting: click the latency header, then reload and check the stored
      // choice is still applied to the node list request.
      const sortRequests: string[] = []
      page.on('request', (request) => {
        const url = new URL(request.url())
        if (
          url.pathname.includes('/nodes') &&
          url.pathname.startsWith('/api/proxy/subscriptions/')
        ) {
          sortRequests.push(url.search)
        }
      })
      await page.getByRole('columnheader', { name: /Latency/ }).click()
      await expect
        .poll(() => sortRequests.at(-1) ?? '')
        .toContain('sort=latency')
      await page.reload()
      await page
        .getByRole('tab', { name: 'Subscriptions', exact: true })
        .click()
      await page
        .getByRole('button', {
          name: `View nodes ${subscriptionName}`,
          exact: true,
        })
        .click()
      await expect
        .poll(() => sortRequests.at(-1) ?? '')
        .toContain('sort=latency')
      page.removeAllListeners('request')

      // A group is enabled as one exit of its own, and stays enabled.
      await page.getByRole('button', { name: 'Groups', exact: true }).click()
      const card = groupCard(page, groupName)
      await card
        .getByRole('button', { name: `Enable ${groupName}`, exact: true })
        .click()
      await answerVerification(page)
      await expect(
        card.getByRole('button', { name: `Disable ${groupName}`, exact: true })
      ).toBeVisible()
      await testInfo.attach(`subscription-group-enabled-${width}`, {
        body: await page.screenshot({ animations: 'disabled' }),
        contentType: 'image/png',
      })

      // The synced group is selectable as a channel egress group.
      const groups = await apiRequest<{ items: EgressGroupView[] }>(
        page,
        '/api/proxy/egress/groups',
        { params: { p: 1, page_size: 100 } }
      )
      const group = groups.data?.items?.find(
        (item) =>
          item.name === groupName &&
          item.source_subscription_id ===
            String(importedBody.data.subscription_id)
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
