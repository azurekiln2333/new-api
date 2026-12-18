import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SystemOption = { key: string; value: string }

// Uses the real gateway and its existing options/provider endpoints. Root runs
// this suite in Actions after the regrouped frontend is embedded in the binary.
test('regrouped settings preserve OAuth tabs, unsaved changes, canonical bookmarks and search', async ({ page }) => {
  test.setTimeout(180_000)
  await loginAsRoot(page)
  const options = await apiRequest<SystemOption[]>(page, '/api/option/')
  const original = options.data?.filter((option) =>
    ['GitHubClientId', 'oauth.allowed_origins'].includes(option.key)
  )
  if (!original || original.length !== 2) {
    throw new Error('OAuth options are missing from the isolated system')
  }

  try {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: {
        options: [
          { key: 'GitHubClientId', value: 'e2e-saved-github' },
          { key: 'oauth.allowed_origins', value: 'https://e2e-login.example.com' },
        ],
      },
    })

    for (const width of [1440, 375]) {
      await page.setViewportSize({ width, height: 900 })
      for (const theme of ['light', 'dark']) {
        await page.goto('/system-settings/auth/oauth')
        await page.evaluate((value) => {
          document.documentElement.classList.remove('light', 'dark')
          document.documentElement.classList.add(value)
        }, theme)
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))
        await expect(page.getByRole('heading', { name: 'OAuth', exact: true })).toBeVisible()
        const integrations = page.getByRole('tab', { name: 'OAuth Integrations', exact: true })
        const domains = page.getByRole('tab', { name: 'OAuth login domains', exact: true })
        const custom = page.getByRole('tab', { name: 'Custom OAuth', exact: true })
        await integrations.focus()
        await page.keyboard.press('ArrowRight')
        await page.keyboard.press('Enter')
        await expect(domains).toHaveAttribute('aria-selected', 'true')
        await integrations.click()
        await expect(integrations).toHaveAttribute('aria-selected', 'true')
        const github = page.getByRole('textbox', { name: 'Client ID', exact: true })
        await github.fill('e2e-unsaved-github')
        await domains.click()
        const websites = page.getByRole('textbox', { name: 'Allowed login websites', exact: true })
        await expect(websites).toHaveValue('https://e2e-login.example.com')
        await custom.click()
        await expect(page.getByRole('button', { name: 'Add Provider', exact: true })).toBeVisible()
        await expect(page.getByRole('button', { name: 'Save Changes', exact: true })).toHaveCount(0)
        await integrations.click()
        await expect(github).toHaveValue('e2e-unsaved-github')
        await expect(page.getByRole('button', { name: 'Save Changes', exact: true })).toHaveCount(1)
        await page.getByRole('button', { name: 'Reset', exact: true }).click()
        await expect(github).toHaveValue('e2e-saved-github')

        await domains.click()
        await websites.fill('https://e2e-unsaved.example.com')
        await integrations.click()
        // Search is the real command menu shared with the settings navigation.
        await page.keyboard.press('Control+k')
        await page.getByRole('option', { name: 'Security & Limits Bot Protection', exact: true }).click()
        const guard = page.getByRole('alertdialog', { name: 'Unsaved changes', exact: true })
        await expect(guard).toBeVisible()
        await guard.getByRole('button', { name: 'Stay', exact: true }).click()
        await expect(page).toHaveURL(/\/system-settings\/auth\/oauth$/)
        await domains.click()
        await expect(websites).toHaveValue('https://e2e-unsaved.example.com')
        await page.getByRole('button', { name: 'Reset', exact: true }).click()
        await expect(websites).toHaveValue('https://e2e-login.example.com')
        await expect(page.getByRole('button', { name: 'Reset', exact: true })).toBeDisabled()
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))
        await page.screenshot({ path: test.info().outputPath(`oauth-settings-${width}-${theme}.png`), animations: 'disabled' })
      }
    }

    for (const [oldSection, target] of [
      ['oauth-domains', '/system-settings/auth/oauth'],
      ['custom-oauth', '/system-settings/auth/oauth'],
      ['bot-protection', '/system-settings/security/bot-protection'],
    ]) {
      await page.goto(`/system-settings/auth/${oldSection}?from=bookmark#configuration`)
      await expect(page).toHaveURL(new RegExp(`${target}\\?from=bookmark#configuration$`))
    }
    await expect(page.getByRole('heading', { name: 'Bot Protection', exact: true })).toBeVisible()
    await expect(page.getByRole('switch', { name: 'Enable Turnstile', exact: true })).toBeVisible()

    await page.keyboard.press('Control+k')
    await expect(page.getByRole('option', { name: 'Authentication OAuth', exact: true })).toBeVisible()
    await expect(page.getByRole('option', { name: /Authentication.*OAuth login domains/ })).toHaveCount(0)
    await expect(page.getByRole('option', { name: /Authentication.*Custom OAuth/ })).toHaveCount(0)
    await page.getByRole('option', { name: 'Authentication OAuth', exact: true }).click()
    await expect(page).toHaveURL(/\/system-settings\/auth\/oauth$/)
    const github = page.getByRole('textbox', { name: 'Client ID', exact: true })
    const domainsTab = page.getByRole('tab', { name: 'OAuth login domains', exact: true })
    await domainsTab.click()
    const persistedWebsites = page.getByRole('textbox', { name: 'Allowed login websites', exact: true })
    await persistedWebsites.fill('https://e2e-persisted.example.com')
    const domainSaveResponse = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/option/' && response.request().method() === 'PUT')
    await page.getByRole('button', { name: 'Save Changes', exact: true }).click()
    expect((await domainSaveResponse).ok()).toBe(true)
    await page.getByRole('tab', { name: 'OAuth Integrations', exact: true }).click()
    await github.fill('e2e-persisted-github')
    const saveResponse = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/option/batch' && response.request().method() === 'PUT')
    await page.getByRole('button', { name: 'Save Changes', exact: true }).click()
    const savedResponse = await saveResponse
    expect(savedResponse.ok()).toBe(true)
    expect(await savedResponse.json()).toMatchObject({ success: true })
    await expect(page.getByRole('button', { name: 'Save Changes', exact: true })).toBeEnabled()
    await expect(page.getByRole('button', { name: 'Reset', exact: true })).toBeDisabled()
    await page.reload()
    await expect(github).toHaveValue('e2e-persisted-github')
    const saved = await apiRequest<SystemOption[]>(page, '/api/option/')
    expect(saved.data?.find((option) => option.key === 'GitHubClientId')?.value).toBe('e2e-persisted-github')
    expect(saved.data?.find((option) => option.key === 'oauth.allowed_origins')?.value).toBe('https://e2e-persisted.example.com')
    // The reloaded page, not the request we just made, proves the domains save.
    await page.getByRole('tab', { name: 'OAuth login domains', exact: true }).click()
    await expect(page.getByRole('textbox', { name: 'Allowed login websites', exact: true })).toHaveValue('https://e2e-persisted.example.com')

    // The navigation and command menu use the same existing settings config.
    // Check the actual desktop/mobile groups and keep all content links usable.
    for (const width of [1440, 375]) {
      await page.setViewportSize({ width, height: 900 })
      for (const theme of ['light', 'dark']) {
        await page.goto('/system-settings/content/chat')
        await expect(page.getByRole('heading', { name: 'Chat Presets', exact: true })).toBeVisible()
        await expect(page.getByText('Client presets appear in the Import configuration dialog on API Keys.', { exact: true })).toBeVisible()
        await expect(page.getByRole('tab', { name: 'Visual', exact: true })).toBeVisible()
        await expect(page.getByRole('tab', { name: 'JSON', exact: true })).toBeVisible()
        await expect(page.getByRole('button', { name: 'Save chat settings', exact: true })).toBeVisible()
        if (width === 375) await page.getByRole('button', { name: 'Toggle Sidebar', exact: true }).click()
        const sidebar = page.locator('[data-slot="sidebar-content"]:visible')
        // Collapsible group triggers render through CollapsibleTrigger, which
        // owns data-slot="collapsible-trigger" on the same element.
        const groups = sidebar.locator(
          '[data-slot="sidebar-menu-button"], [data-slot="collapsible-trigger"]'
        )
        await expect(groups).toHaveText([
          'Site & Branding', 'Console Content', 'Authentication', 'Billing & Payment',
          'Models', 'Request policies', 'Security & Limits', 'Operations',
        ])
        const contentLinks = [
          'dashboard', 'announcements', 'api-info', 'faq', 'uptime-kuma', 'chat', 'drawing',
        ]
        for (const section of contentLinks) {
          await expect(sidebar.locator(`a[href="/system-settings/content/${section}"]`)).toBeVisible()
        }
        await page.evaluate((value) => {
          document.documentElement.classList.remove('light', 'dark')
          document.documentElement.classList.add(value)
        }, theme)
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))
        await sidebar.screenshot({ path: test.info().outputPath(`settings-content-navigation-${width}-${theme}.png`), animations: 'disabled' })
        if (width === 375) await page.keyboard.press('Escape')
      }
    }
  } finally {
    await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options: original } })
  }
})
