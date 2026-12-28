import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const endpoint = 'https://synthetic-org-9001.cnb.run'
const password = process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!'

async function securityProof(
  page: Page,
  action: string,
  ids: number[],
  expectedRevision?: string
): Promise<string> {
  const response = await apiRequest<{ proof_token: string }>(
    page,
    '/api/verify',
    {
      method: 'POST',
      data: {
        method: 'password',
        password,
        scope: 'admin.account.manage',
        // Rotating a registration token binds the revision the operator saw, so
        // the proof cannot be replayed against a later revision.
        context: expectedRevision
          ? { action, ids, expected_revision: expectedRevision }
          : { action, ids },
      },
    }
  )
  if (!response.data?.proof_token) {
    throw new Error('CNB management verification did not issue a proof')
  }
  return response.data.proof_token
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`CNB organization registration rotates and invalidates token at ${width}px in ${theme}`, async ({
      page,
    }) => {
      test.setTimeout(180_000)
      await page.setViewportSize({ width, height: 1000 })
      await page.addInitScript(
        (mode) => localStorage.setItem('theme', mode),
        theme
      )
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)

      const org = `e2e-cnb-${randomUUID().slice(0, 8)}`
      const created = await apiRequest<{ id: number }>(page, '/api/account/', {
        method: 'POST',
        data: {
          name: org,
          platform: 'cnb',
          type: 'apikey',
          credentials: { apiKey: 'synthetic-workspace-api-key' },
          extra_json: JSON.stringify({
            org,
            repo: `${org}/repository`,
            upstreamMode: 'inherit',
          }),
        },
      })
      const accountId = created.data?.id
      expect(accountId).toBeGreaterThan(0)
      let currentToken = ''

      try {
        await page.goto(`/accounts?filter=${encodeURIComponent(org)}`)
        // CNB organizations are ordinary credentials rows; there is no
        // dedicated CNB tab any more.
        await expect(page.getByRole('tab')).toHaveCount(0)
        const row = page.getByRole(width >= 640 ? 'row' : 'group', {
          name: `Details #${accountId}: ${org}`,
        })
        await expect(row).toBeVisible()
        // Design 12-24 rule 9: at 375 the row is a single-column card with no
        // table header, and the page never scrolls horizontally.
        if (width < 640) {
          await expect(page.getByRole('columnheader')).toHaveCount(0)
          await expect(
            page.evaluate(
              () => document.documentElement.scrollWidth <= innerWidth
            )
          ).resolves.toBe(true)
          const cardBox = (await row.boundingBox())!
          expect(cardBox.width).toBeLessThanOrEqual(width)
          expect(cardBox.x).toBeGreaterThanOrEqual(0)
          expect(cardBox.x + cardBox.width).toBeLessThanOrEqual(width)
          await expect(
            row.evaluate(
              (element) => element.scrollWidth <= element.clientWidth
            )
          ).resolves.toBe(true)
        }
        // The platform is a logo; its name is the label.
        await expect(
          row.locator('[data-slot=account-platform-icon]')
        ).toHaveAttribute('aria-label', 'CNB')
        await expect(row).toContainText('Unknown')
        await expect(row).not.toContainText('synthetic-workspace-api-key')

        // The row keeps its icon-only Edit and More actions; Manage, group,
        // tags, Pin, Hide and Delete live in the row's More menu.
        const edit = row.getByRole('button', { name: 'Edit', exact: true })
        await expect(edit).toBeVisible()
        await expect(edit).toHaveAttribute('aria-label', 'Edit')
        await expect(edit).toHaveText('')
        await expect(
          row.getByRole('button', { name: 'Test', exact: true })
        ).toHaveCount(0)
        // Design 12-24 rule 4: the More trigger is an icon-only button named
        // by aria-label. The account row menu trigger is `More actions for <name>`.
        const rowMore = row.getByRole('button', {
          name: `More actions for ${org}`,
          exact: true,
        })
        await expect(rowMore).toHaveAttribute(
          'aria-label',
          `More actions for ${org}`
        )
        await expect(rowMore).toHaveText('')
        await rowMore.click()
        for (const name of [
          'Manage',
          'Change group',
          'Edit tags',
          'Pin',
          'Hide',
          'Delete',
        ]) {
          const action = page.getByRole('menuitem', { name, exact: true })
          await expect(action).toBeVisible()
          await expect(action).toHaveText(name)
        }
        await page.keyboard.press('Escape')

        await row.getByText(org, { exact: true }).click()
        const details = page.getByRole('dialog', {
          name: 'Account details',
          exact: true,
        })
        await expect(details).toBeVisible()
        const organization = details.getByRole('region', {
          name: 'CNB organization',
          exact: true,
        })
        await expect(organization).toBeVisible()
        await expect(organization).not.toContainText(
          'synthetic-workspace-api-key'
        )

        await organization
          .getByRole('button', {
            name: 'Rotate registration token',
            exact: true,
          })
          .click()
        const confirmation = page.getByRole('alertdialog', {
          name: 'Rotate registration token',
          exact: true,
        })
        await confirmation
          .getByRole('button', { name: 'Rotate token', exact: true })
          .click()
        // The verification dialog takes the operation title, so it is named after
        // the action rather than the generic "Security verification" heading.
        const verification = page.getByRole('dialog', {
          name: 'Rotate registration token',
          exact: true,
        })
        await expect(verification).toBeVisible()
        await verification
          .getByLabel('Password', { exact: true })
          .and(page.locator('input'))
          .fill(password)
        await verification
          .getByRole('button', { name: 'Verify', exact: true })
          .click()

        const acknowledgement = page.getByRole('dialog', {
          name: 'Registration token rotated',
          exact: true,
        })
        await expect(acknowledgement).toBeVisible()
        currentToken =
          (await acknowledgement.locator('code').first().textContent()) ?? ''
        expect(currentToken.length).toBeGreaterThanOrEqual(32)
        expect(currentToken).not.toBe('synthetic-workspace-api-key')

        // The proof binds the revision it was minted for. The account was created
        // without a registration token, so it started at revision 0 and the UI
        // rotation above moved it to revision 1. This call mints a fresh token at
        // revision 1, its own rotation records revision 2, and the register
        // callback below records revision 3.
        const staleProof = await securityProof(
          page,
          'rotate-registration-token',
          [accountId!],
          '1'
        )
        const rotated = await apiRequest<{
          registration_token: string
          revision: string
        }>(page, `/api/account/cnb/orgs/${accountId}/rotate`, {
          method: 'POST',
          headers: { 'X-Security-Proof': staleProof },
          data: { expected_revision: '1' },
        })
        const nextToken = rotated.data?.registration_token ?? ''
        expect(nextToken).not.toBe('')
        expect(nextToken).not.toBe(currentToken)

        const staleResponse = await page.request.fetch(
          '/api/account/cnb/register',
          {
            method: 'POST',
            headers: {
              'X-Reg-Token': currentToken,
              Origin: new URL(page.url()).origin,
            },
            data: { uri: endpoint },
            maxRedirects: 0,
            maxRetries: 0,
          }
        )
        expect(staleResponse.status()).toBeGreaterThanOrEqual(400)
        const staleText = await staleResponse.text()
        expect(staleText).not.toContain(currentToken)
        await staleResponse.dispose()

        const callback = await page.request.fetch('/api/account/cnb/register', {
          method: 'POST',
          headers: {
            'X-Reg-Token': nextToken,
            Origin: new URL(page.url()).origin,
          },
          data: { uri: endpoint },
          maxRedirects: 0,
          maxRetries: 0,
        })
        expect(callback.ok()).toBe(true)
        expect(callback.headers()['cache-control']).toContain('no-store')
        const receipt = (await callback.json()) as {
          ok: boolean
          account_id: number
          org: string
          endpoint: string
          registered_at: number
          revision: string
        }
        expect(receipt).toMatchObject({
          ok: true,
          account_id: accountId,
          org,
          endpoint,
        })
        expect(receipt.registered_at).toBeGreaterThan(0)
        expect(receipt.revision).toBe('3')
        expect(JSON.stringify(receipt)).not.toContain(nextToken)
        await callback.dispose()
        await expect(
          page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth
          )
        ).resolves.toBe(true)
      } finally {
        const cleanupProof = await securityProof(page, 'delete', [accountId!])
        await apiRequest(page, '/api/account/batch/delete', {
          method: 'POST',
          headers: { 'X-Security-Proof': cleanupProof },
          data: { ids: [accountId] },
        })
      }
    })
  }
}
