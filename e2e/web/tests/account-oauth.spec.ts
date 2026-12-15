import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { prepareAccountOAuthProvider } from './helpers/account-oauth-provider'
import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

// The browser uses the actual gateway for session-bound enrollment. Only the fixed
// external Claude token endpoint is served by a private-CA loopback fixture.
for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`account OAuth callback binding and successful enrollment at ${width} in ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 1000 })
      await page.addInitScript((mode) => {
        localStorage.setItem('theme', mode)
      }, theme)
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)
      await page.goto('/accounts')
      await page
        .getByRole('button', { name: 'Create account', exact: true })
        .click()
      const drawer = page.getByRole('dialog', {
        name: 'Create account',
        exact: true,
      })
      await drawer
        .getByRole('button', { name: 'Next step', exact: true })
        .click()
      await drawer
        .getByRole('combobox', { name: 'Connection method', exact: true })
        .click()
      await page
        .getByRole('option', {
          name: 'Online OAuth authorization',
          exact: true,
        })
        .click()
      await expect(
        drawer.getByLabel('Access token', { exact: true })
      ).toHaveCount(0)
      await drawer
        .getByRole('button', { name: 'Next step', exact: true })
        .click()
      const accountName = `e2e-oauth-${width}-${theme}-${randomUUID()}`
      await drawer.getByLabel('Name', { exact: true }).fill(accountName)
      let verificationPosts = 0
      page.on('request', (request) => {
        if (
          request.method() === 'POST' &&
          new URL(request.url()).pathname === '/api/verify'
        )
          verificationPosts++
      })
      const start = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === '/api/account/oauth/start'
      )
      await drawer
        .getByRole('button', {
          name: 'Start account authorization',
          exact: true,
        })
        .click()
      const started = await start
      expect(started.ok()).toBe(true)
      expect(started.request().headers()['x-security-proof']).toBeUndefined()
      await expect(
        page.getByRole('dialog', { name: 'Security verification', exact: true })
      ).toHaveCount(0)
      const payload = await started.json()
      expect(payload.success).toBe(true)
      const link = drawer.getByRole('link', {
        name: 'Open provider authorization',
        exact: true,
      })
      const authorizationURL = new URL((await link.getAttribute('href')) ?? '')
      expect(authorizationURL.origin + authorizationURL.pathname).toBe(
        'https://claude.com/cai/oauth/authorize'
      )
      await expect(link).toHaveAttribute('rel', 'noopener noreferrer')
      const provider = await prepareAccountOAuthProvider(
        authorizationURL.toString()
      )
      let createdAccountID: number | undefined
      try {
        const invalidCallback = new URL(provider.callbackURL)
        invalidCallback.searchParams.set('state', 'synthetic-wrong-state')
        await drawer
          .getByLabel('Authorization callback URL', { exact: true })
          .fill(invalidCallback.toString())
        const complete = page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname === '/api/account/oauth/complete'
        )
        await drawer
          .getByRole('button', {
            name: 'Complete account authorization',
            exact: true,
          })
          .click()
        const invalidCompletion = await complete
        expect(invalidCompletion.status()).toBe(400)
        expect((await invalidCompletion.json()).code).toBe(
          'ACCOUNT_OAUTH_INVALID'
        )
        await expect(drawer.getByRole('alert')).toHaveText('Invalid parameters')
        await expect(
          drawer.getByLabel('Authorization callback URL', { exact: true })
        ).toHaveValue('')
        const browserResponses: string[] = []
        const responseReads: Promise<void>[] = []
        const consoleMessages: string[] = []
        const browserRequests: string[] = []
        page.on('console', (message) => consoleMessages.push(message.text()))
        page.on('request', (request) =>
          browserRequests.push(request.postData() ?? '')
        )
        page.on('response', (response) => {
          if (new URL(response.url()).pathname.startsWith('/api/account')) {
            responseReads.push(
              response.text().then(
                (body) => {
                  browserResponses.push(body)
                },
                () => {}
              )
            )
          }
        })
        expect(await provider.snapshot()).toEqual({
          tokenPosts: 0,
          acceptedTokenPosts: 0,
          rejectedTokenPosts: 0,
          pkceVerified: false,
        })
        await drawer
          .getByLabel('Authorization callback URL', { exact: true })
          .fill(provider.callbackURL)
        const success = page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname === '/api/account/oauth/complete'
        )
        await drawer
          .getByRole('button', {
            name: 'Complete account authorization',
            exact: true,
          })
          .click()
        const completed = await success
        expect(completed.ok()).toBe(true)
        const result = await completed.json()
        expect(result.success).toBe(true)
        expect(result.data.status).toBe('succeeded')
        expect(result.data.platform).toBe('anthropic')
        expect(result.data.type).toBe('oauth')
        expect(result.data.flow_id).toBe(payload.data.flow_id)
        expect(result.data.name).toBe(accountName)
        expect(verificationPosts).toBe(0)
        createdAccountID = result.data.account_id
        expect(createdAccountID).toBeGreaterThan(0)
        await expect(drawer).toHaveCount(0)
        const row = page.getByRole(width === 375 ? 'group' : 'row', {
          name: `Details #${createdAccountID}: ${accountName}`,
          exact: true,
        })
        await expect(row).toBeVisible()
        const storedAccount = await apiRequest<{
          credentials_masked: Record<string, string>
        }>(page, `/api/account/${createdAccountID}`)
        expect(storedAccount.data?.credentials_masked).toMatchObject({
          access_token: 'set',
          refresh_token: 'set',
        })
        browserResponses.push(JSON.stringify(storedAccount))
        const accounts = await apiRequest<{
          items: { id: number; name: string }[]
        }>(page, '/api/account/', { params: { keyword: accountName } })
        expect(
          accounts.data?.items
            .filter((account) => account.name === accountName)
            .map((account) => account.id)
        ).toEqual([createdAccountID])
        await page.reload()
        await expect(row).toBeVisible()
        expect(await provider.snapshot()).toEqual({
          tokenPosts: 1,
          acceptedTokenPosts: 1,
          rejectedTokenPosts: 0,
          pkceVerified: true,
        })
        if (!createdAccountID)
          throw new Error(
            'OAuth completion did not identify the created account'
          )
        expect(provider.storage(createdAccountID)).toEqual({
          credentialEncrypted: true,
          plaintextPresent: false,
          credentialMatches: true,
        })
        expect(await provider.output()).toEqual({ plaintextPresent: false })
        await Promise.all(responseReads)
        const browserState = await page.evaluate(() =>
          JSON.stringify({
            local: { ...localStorage },
            session: { ...sessionStorage },
            html: document.documentElement.outerHTML,
          })
        )
        const visibleEvidence = JSON.stringify({
          browserResponses,
          browserRequests,
          consoleMessages,
          browserState,
        })
        for (const secret of Object.values(provider.credentials))
          expect(visibleEvidence.includes(secret)).toBe(false)
        expect(browserState.includes(payload.data.flow_id)).toBe(false)
        expect(browserState.includes(provider.callbackURL)).toBe(false)
      } finally {
        try {
          if (createdAccountID) {
            const proof = await apiRequest<{ proof_token: string }>(
              page,
              '/api/verify',
              {
                method: 'POST',
                data: {
                  method: 'password',
                  password:
                    process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
                  scope: 'admin.account.manage',
                  context: { action: 'delete', ids: [createdAccountID] },
                },
              }
            )
            if (!proof.data?.proof_token)
              throw new Error('OAuth fixture cleanup proof was not returned')
            await apiRequest(page, '/api/account/batch/delete', {
              method: 'POST',
              headers: { 'X-Security-Proof': proof.data.proof_token },
              data: { ids: [createdAccountID] },
            })
          }
        } finally {
          await provider.dispose()
        }
      }
      const persisted = await page.evaluate(() =>
        JSON.stringify({
          local: { ...localStorage },
          session: { ...sessionStorage },
        })
      )
      expect(persisted).not.toContain(payload.data.flow_id)
      expect(persisted).not.toContain(provider.callbackURL)
      await expect(drawer).toHaveCount(0)
      await expect(
        page.getByRole('heading', { name: 'Accounts', exact: true })
      ).toBeVisible()
    })
  }
}
