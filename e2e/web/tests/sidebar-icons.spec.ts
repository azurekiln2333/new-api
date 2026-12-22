import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Locator, Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

// The lucide classes of every glyph rendered inside each sidebar entry, in
// rendering order. A collapsible entry also draws its chevron, so an entry can
// carry more than one glyph; two entries must never resolve to the same set.
async function sidebarEntryIcons(sidebar: Locator): Promise<string[]> {
  return sidebar.evaluate((element) => {
    const entries = Array.from(
      element.querySelectorAll(
        '[data-slot="sidebar-menu-item"], [data-slot="sidebar-menu-sub-item"]'
      )
    )
    return entries.map((entry) =>
      Array.from(entry.querySelectorAll('svg.lucide'))
        .map((svg) =>
          Array.from(svg.classList)
            .filter((name) => name.startsWith('lucide-'))
            .sort()
            .join(' ')
        )
        .join('|')
    )
  })
}

function duplicatedIcons(entries: string[]): string[] {
  const seen = new Set<string>()
  const duplicates: string[] = []
  for (const icon of entries) {
    if (!icon) continue
    if (seen.has(icon)) duplicates.push(icon)
    seen.add(icon)
  }
  return duplicates
}

async function openSidebar(page: Page, width: number): Promise<Locator> {
  if (width === 390) {
    await page.getByRole('button', { name: 'Toggle Sidebar', exact: true }).first().click()
  }
  const sidebar = page.locator('[data-slot="sidebar-content"]:visible')
  await expect(sidebar).toBeVisible()
  return sidebar
}

for (const width of [1440, 390]) {
  test(`every root sidebar entry owns a distinct icon at ${width}px`, async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    await page.goto('/dashboard/overview')
    const sidebar = await openSidebar(page, width)
    const entries = await sidebarEntryIcons(sidebar)
    expect(entries.length).toBeGreaterThan(20)
    expect(entries.filter((icon) => icon.length === 0)).toEqual([])
    expect(duplicatedIcons(entries)).toEqual([])
    await page.screenshot({
      path: testInfo.outputPath(`sidebar-icons-${width}.png`),
      fullPage: true,
    })
  })

  test(`the channel egress node policy sits above the proxy address at ${width}px`, async ({ page }) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const channelName = `sidebar-icons-order-${width}-${randomUUID().slice(0, 8)}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: channelName,
          type: 1,
          status: 1,
          key: 'sidebar-icons-order-key',
          models: 'gpt-4o-mini',
          group: 'default',
          base_url: 'https://upstream.example.test',
        },
      },
    })
    const id = created.data?.ids[0]
    if (!id) throw new Error('The channel order fixture was not created')
    try {
      await page.evaluate(() => {
        localStorage.setItem('channels:view-mode', 'card')
        localStorage.setItem('channel-status-filter', 'all')
        localStorage.setItem('enable-tag-mode', 'false')
      })
      await page.goto(`/channels/?filter=${channelName}`)
      const row = page.locator(`[data-sortable-id="channel:${id}"]`)
      await expect(row).toBeVisible()
      await row.getByRole('button', { name: 'Open menu', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
      const editor = page.getByRole('dialog', { name: 'Edit Channel', exact: true })
      await editor.getByRole('tab', { name: /Other Settings/ }).click()
      const egress = editor.locator('[data-egress-policy]')
      const proxy = editor.getByLabel('Proxy Address', { exact: true })
      await expect(egress).toBeVisible()
      await expect(proxy).toBeVisible()
      const proxyFollowsEgress = await egress.evaluate((policy, addressId) => {
        const address = document.getElementById(addressId)
        if (!address) return null
        return Boolean(
          policy.compareDocumentPosition(address) &
            Node.DOCUMENT_POSITION_FOLLOWING
        )
      }, await proxy.getAttribute('id') ?? '')
      expect(proxyFollowsEgress).toBe(true)
      await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(editor).toHaveCount(0)
    } finally {
      await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
    }
  })
}
