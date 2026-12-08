import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type CodeRecord = { id: number; key: string; name: string }

for (const kind of ['redemption', 'invitation'] as const) {
  for (const mobile of [false, true]) {
    test(`${kind} ${mobile ? 'card' : 'row'} opens full details without intercepting selection`, async ({
      page,
    }) => {
      if (mobile) await page.setViewportSize({ width: 390, height: 844 })
      await loginAsRoot(page)
      if (kind === 'redemption') {
        await apiRequest(page, '/api/option/payment_compliance', {
          method: 'POST',
          data: { confirmed: true },
        })
      }

      const name = `e2e-${kind}-${mobile ? 'm' : 'd'}`
      const created = await apiRequest<string[]>(page, `/api/${kind}/`, {
        method: 'POST',
        params: { operation_id: randomUUID() },
        data: {
          name,
          count: 1,
          expired_time: 0,
          ...(kind === 'redemption' ? { quota: 500_000 } : {}),
        },
      })
      expect(created.data).toHaveLength(1)
      const key = created.data![0]
      const listed = await apiRequest<{ items: CodeRecord[] }>(
        page,
        `/api/${kind}/`,
        { params: { p: 1, page_size: 100 } }
      )
      const code = listed.data?.items.find((item) => item.key === key)
      expect(code).toBeDefined()

      try {
        await page.goto(`/${kind}-codes`)
        const row = page.getByRole(mobile ? 'group' : 'row', {
          name: `Details #${code!.id}: ${name}`,
          exact: true,
        })
        await expect(row).toBeVisible()
        const dialog = page.getByRole('dialog', {
          name:
            kind === 'redemption'
              ? 'Redemption code details'
              : 'Invitation code details',
          exact: true,
        })

        if (!mobile || kind === 'invitation') {
          const checkbox = row.getByRole('checkbox')
          await checkbox.click()
          await expect(checkbox).toBeChecked()
          await expect(dialog).toHaveCount(0)
          if (kind === 'invitation') {
            await expect(checkbox).toBeFocused()
            await page.keyboard.press('Space')
            await expect(checkbox).not.toBeChecked()
            await expect(checkbox).toBeFocused()
            await expect(dialog).toHaveCount(0)
          }
        }

        if (kind === 'invitation') {
          // The name is a focusable truncation control; row activation keeps
          // that control independent and uses an ordinary status cell instead.
          await row.getByText(name, { exact: true }).click()
          await expect(dialog).toHaveCount(0)
          await row.getByText('Unused', { exact: true }).click()
        } else {
          await row.getByText(name, { exact: true }).click()
        }
        await expect(dialog).toBeVisible()
        await expect(dialog.getByText(key, { exact: true })).toBeVisible()
        await expect(dialog.getByText('Full Code', { exact: true })).toBeVisible()
        await page.keyboard.press('Escape')
        await expect(dialog).toHaveCount(0)
        await expect(row).toBeFocused()
        await page.keyboard.press('Enter')
        await expect(dialog).toBeVisible()
        await expect(dialog.getByText(key, { exact: true })).toBeVisible()
        await page.keyboard.press('Escape')
        await expect(dialog).toHaveCount(0)
      } finally {
        if (code) {
          await apiRequest(page, `/api/${kind}/batch`, {
            method: 'POST',
            data: { ids: [code.id] },
          })
        }
      }
    })
  }
}
