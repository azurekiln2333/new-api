import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { BrowserContext } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot, sessionHeaders } from './helpers/auth'

type Plan = { id: number; title: string; redeem_only: boolean }
type User = { id: number; username: string }
type Code = { id: number; key: string; kind: string; subscription_plan_id: number; status: number }
type Subscription = { id: number; plan_id: number; source: string; start_time: number; end_time: number; amount_total: number }

test('admin generates subscription codes in the shared drawer and a user redeems exactly one entitlement', async ({ page, browser }, testInfo) => {
  await loginAsRoot(page)
  await apiRequest(page, '/api/option/payment_compliance', { method: 'POST', data: { confirmed: true } })
  const suffix = randomUUID().slice(0, 8)
  const title = `Code plan ${suffix} ${'Subscription entitlement long display name '.repeat(5).trim()}`
  const username = `codes-${suffix}`
  const password = 'E2e-Subscription-User-Passw0rd!'
  let plan: Plan | undefined
  let user: User | undefined
  let context: BrowserContext | undefined
  try {
    const created = await apiRequest<Plan>(page, '/api/subscription/admin/plans', {
      method: 'POST',
      data: { plan: { title, enabled: true, redeem_only: true, price_amount: 3, duration_unit: 'day', duration_value: 7, total_amount: 5000, max_purchase_per_user: 1, quota_reset_period: 'daily', allow_balance_pay: true, allow_wallet_overflow: false } },
    })
    plan = created.data
    expect(plan?.id).toBeGreaterThan(0)
    expect(plan?.redeem_only).toBe(true)
    await apiRequest(page, '/api/user/', { method: 'POST', data: { username, password, role: 1 } })
    const users = await apiRequest<{ items: User[] }>(page, '/api/user/search', { params: { keyword: username } })
    user = users.data?.items.find((entry) => entry.username === username)
    expect(user).toBeDefined()
    context = await browser.newContext({ locale: 'en-US', baseURL: new URL(page.url()).origin })
    const userPage = await context.newPage()

    await page.goto('/subscriptions')
    const row = page.getByRole('row').filter({ hasText: title })
    await expect(row).toBeVisible()
    await row.getByRole('button', { name: 'Generate codes', exact: true }).click()
    const drawer = page.getByRole('dialog', { name: 'Create Redemption Code', exact: true })
    await expect(drawer.getByRole('combobox', { name: 'Type', exact: true })).toHaveValue('Subscription')
    await expect(drawer.getByRole('combobox', { name: 'Subscription plan', exact: true })).toHaveValue(title)
    await expect(drawer.getByRole('textbox', { name: 'Name', exact: true })).toBeFocused()
    for (const width of [1440, 375]) {
      await page.setViewportSize({ width, height: 1000 })
      for (const control of [
        drawer.getByRole('combobox', { name: 'Type', exact: true }),
        drawer.getByRole('combobox', { name: 'Subscription plan', exact: true }),
        drawer.getByRole('textbox', { name: 'Name', exact: true }),
        drawer.getByRole('spinbutton', { name: 'Quantity', exact: true }),
        drawer.getByRole('button', { name: 'Save changes', exact: true }),
      ]) {
        await control.scrollIntoViewIfNeeded()
        await expect(control).toBeVisible()
        const bounds = await control.boundingBox()
        if (!bounds) throw new Error('The subscription-code control must have visible bounds')
        expect(bounds.x >= 0 && bounds.x + bounds.width <= width + 1).toBe(true)
      }
      await expect.poll(() => drawer.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
      await drawer.screenshot({ path: testInfo.outputPath(`subscription-code-create-${width}.png`) })
    }
    await page.setViewportSize({ width: 1440, height: 1000 })
    await page.keyboard.press('Escape')
    await expect(drawer).not.toBeVisible()
    const cancelled = await apiRequest<{ items: Code[]; total: number }>(page, '/api/redemption/', {
      params: { kind: 'subscription', subscription_plan_id: plan!.id, page_size: 100 },
    })
    expect(cancelled.data?.total).toBe(0)
    expect(cancelled.data?.items).toEqual([])
    await row.getByRole('button', { name: 'Generate codes', exact: true }).click()
    await expect(drawer.getByRole('combobox', { name: 'Subscription plan', exact: true })).toHaveValue(title)
    await expect(drawer.getByRole('textbox', { name: 'Name', exact: true })).toBeFocused()
    await drawer.getByRole('textbox', { name: 'Name', exact: true }).fill(`batch-${suffix}`)
    await drawer.getByRole('spinbutton', { name: 'Quantity', exact: true }).fill('2')
    await drawer.getByRole('button', { name: 'Save changes', exact: true }).click()
    const exported = page.getByRole('dialog', { name: 'Export codes', exact: true })
    await expect(exported).toBeVisible()
    await expect(exported.getByText('Every code in this create batch', { exact: true })).toBeVisible()
    const downloaded = page.waitForEvent('download')
    await exported.getByRole('button', { name: 'Download', exact: true }).click()
    const download = await downloaded
    expect(await download.failure()).toBeNull()
    expect(download.suggestedFilename()).toMatch(/^redemption-codes-.*[.]txt$/)
    const stream = await download.createReadStream()
    if (!stream) throw new Error('The code export download must be readable')
    let exportedText = ''
    stream.setEncoding('utf8')
    for await (const chunk of stream) exportedText += String(chunk)
    await expect(exported).not.toBeVisible()
    const listed = await apiRequest<{ items: Code[]; total: number }>(page, '/api/redemption/', { params: { kind: 'subscription', subscription_plan_id: plan!.id, page_size: 100 } })
    const codes = listed.data?.items ?? []
    expect(codes).toHaveLength(2)
    expect(codes.every((code) => exportedText.includes(code.key))).toBe(true)
    expect(exportedText.trim().split('\n').length).toBe(2)
    expect(exportedText.includes('Subscription') && exportedText.includes(title.trim())).toBe(true)
    for (const code of codes) {
      expect(code.kind).toBe('subscription')
      expect(code.subscription_plan_id).toBe(plan!.id)
    }
    await page.goto(`/redemption-codes?kind=${encodeURIComponent(JSON.stringify(['subscription']))}&subscription_plan_id=${encodeURIComponent(JSON.stringify([String(plan!.id)]))}`)
    await expect(page.getByRole('columnheader', { name: 'Type', exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: /Subscription plan/ })).toBeVisible()
    await expect(page.getByRole('row', { name: new RegExp(`Details #${codes[0].id}:`) }).getByText('Subscription', { exact: true })).toBeVisible()

    await loginAs(userPage, username, password)
    const before = await apiRequest<{ quota: number; group: string }>(userPage, '/api/user/self')
    // Real server policy, not a hidden/disabled payment button, rejects purchase.
    const denied = await userPage.request.post(new URL('/api/subscription/balance/pay', userPage.url()).toString(), {
      headers: { ...(await sessionHeaders(userPage)), Origin: new URL(userPage.url()).origin },
      data: { plan_id: plan!.id },
      maxRetries: 0,
    })
    try {
      const payload = await denied.json()
      expect(payload.success).toBe(false)
      expect(JSON.stringify(payload)).toContain('This plan is available only through redemption codes')
    } finally {
      await denied.dispose()
    }
    await userPage.goto('/wallet')
    const input = userPage.getByRole('textbox', { name: 'Have a Code?', exact: true })
    await input.fill(codes[0].key)
    await userPage.getByRole('button', { name: 'Redeem', exact: true }).click()
    await expect(userPage.getByText('Subscription redeemed successfully', { exact: true })).toBeVisible()
    await expect(input).toHaveValue('')
    const self = await apiRequest<{ subscriptions: { subscription: Subscription }[] }>(userPage, '/api/subscription/self')
    const granted = self.data?.subscriptions.filter((entry) => entry.subscription.plan_id === plan!.id) ?? []
    expect(granted).toHaveLength(1)
    expect(granted[0].subscription.source).toBe('redemption')
    expect(granted[0].subscription.end_time - granted[0].subscription.start_time).toBe(7 * 24 * 60 * 60)
    expect(granted[0].subscription.amount_total).toBe(5000)
    await expect(userPage.getByText(`${title} · Subscription #${granted[0].subscription.id}`, { exact: true })).toBeVisible()
    const after = await apiRequest<{ quota: number; group: string }>(userPage, '/api/user/self')
    expect(after.data?.quota).toBe(before.data?.quota)
    const adminReadback = await apiRequest<{ subscription: Subscription }[]>(page, `/api/subscription/admin/users/${user!.id}/subscriptions`)
    expect(adminReadback.data?.filter((entry) => entry.subscription.plan_id === plan!.id)).toHaveLength(1)
    await userPage.reload()
    await expect(userPage.getByText(`${title} · Subscription #${granted[0].subscription.id}`, { exact: true })).toBeVisible()
    const reloaded = await apiRequest<{ subscriptions: { subscription: Subscription }[] }>(userPage, '/api/subscription/self')
    expect(reloaded.data?.subscriptions.map((entry) => entry.subscription.id)).toContain(granted[0].subscription.id)
    const redeemed = await apiRequest<Code>(page, `/api/redemption/${codes[0].id}`)
    expect(redeemed.data?.status).toBe(3)
    const unused = await apiRequest<Code>(page, `/api/redemption/${codes[1].id}`)
    expect(unused.data?.status).toBe(1)
  } finally {
    // Attempt every cleanup even after an earlier cleanup fails. Use the real
    // administrative API; deleting a user alone leaves subscription rows behind.
    const cleanupFailures: unknown[] = []
    try {
      await context?.close()
    } catch (error) {
      cleanupFailures.push(error)
    }
    try {
      if (plan) {
        const issued = await apiRequest<{ items: Code[] }>(page, '/api/redemption/', {
          params: { kind: 'subscription', subscription_plan_id: plan.id, page_size: 100 },
        })
        const ids = issued.data?.items.map((code) => code.id) ?? []
        if (ids.length) await apiRequest(page, '/api/redemption/batch', { method: 'POST', data: { ids } })
      }
    } catch (error) {
      cleanupFailures.push(error)
    }
    try {
      if (!user) {
        const users = await apiRequest<{ items: User[] }>(page, '/api/user/search', { params: { keyword: username } })
        user = users.data?.items.find((entry) => entry.username === username)
      }
      if (user) {
        const subscriptions = await apiRequest<{ subscription: Subscription }[]>(page, `/api/subscription/admin/users/${user.id}/subscriptions`)
        for (const entry of subscriptions.data ?? []) {
          await apiRequest(page, `/api/subscription/admin/user_subscriptions/${entry.subscription.id}`, { method: 'DELETE' })
        }
        const remaining = await apiRequest<{ subscription: Subscription }[]>(page, `/api/subscription/admin/users/${user.id}/subscriptions`)
        expect(remaining.data).toEqual([])
      }
    } catch (error) {
      cleanupFailures.push(error)
    }
    try {
      if (plan) await apiRequest(page, `/api/subscription/admin/plans/${plan.id}`, { method: 'PATCH', data: { enabled: false } })
    } catch (error) {
      cleanupFailures.push(error)
    }
    try {
      if (user) {
        // A fresh, target/session-bound proof is consumed once, matching the
        // existing main administrator sensitive-action verification chain.
        const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
          method: 'POST',
          data: {
            scope: 'admin.user.delete',
            context: { user_id: user.id },
            method: 'password',
            password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
          },
        })
        expect(proof.data?.proof_token).toBeTruthy()
        await apiRequest(page, `/api/user/${user.id}`, {
          method: 'DELETE',
          headers: { 'X-Security-Proof': proof.data!.proof_token },
        })
        const remaining = await apiRequest<{ items: User[] }>(page, '/api/user/search', { params: { keyword: username } })
        expect(remaining.data?.items.some((entry) => entry.username === username)).toBe(false)
      }
    } catch (error) {
      cleanupFailures.push(error)
    }
    expect(cleanupFailures).toEqual([])
  }
})
