import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot } from './helpers/auth'

type CodeKind = 'redemption' | 'invitation'
type CodeRecord = { id: number; key: string; name: string; status: number }
type CodeFixture = { kind: CodeKind; keys: string[]; codes: CodeRecord[] }
type RegistrationFixture = {
  userId?: number
  username: string
  password: string
  registrationAttempted: boolean
}
type Option = { key: string; value: string }

async function createCodeStates(
  page: Page,
  suffix: string,
  fixtures: CodeFixture[]
): Promise<void> {
  for (const kind of ['redemption', 'invitation'] as const) {
    const created = await apiRequest<string[]>(page, `/api/${kind}/`, {
      method: 'POST',
      params: { operation_id: randomUUID() },
      data: {
        name: `cc-${suffix}`,
        count: 4,
        expired_time: 0,
        ...(kind === 'redemption' ? { quota: 500_000 } : {}),
      },
    })
    const fixture: CodeFixture = { kind, keys: created.data ?? [], codes: [] }
    fixtures.push(fixture)
    expect(created.data).toHaveLength(4)
    const listed = await apiRequest<{ items: CodeRecord[] }>(
      page,
      kind === 'redemption' ? '/api/redemption/search' : '/api/invitation/',
      {
        params: { p: 1, page_size: 100, keyword: `cc-${suffix}` },
      }
    )
    const codes = fixture.keys.map((key) =>
      listed.data!.items.find((code) => code.key === key)!
    )
    expect(codes.every(Boolean)).toBe(true)
    fixture.codes.push(...codes)
    for (const [index, state] of [
      'active',
      'disabled',
      'used',
      'expired',
    ].entries()) {
      const code = codes[index]
      code.name = `cc-${suffix}-${state}`
      await apiRequest(page, `/api/${kind}/`, {
        method: 'PUT',
        data: {
          id: code.id,
          name: code.name,
          expired_time:
            state === 'expired' ? Math.floor(Date.now() / 1000) + 300 : 0,
          ...(kind === 'redemption' ? { quota: 500_000 } : {}),
        },
      })
      if (state === 'disabled') {
        await apiRequest(
          page,
          `/api/${kind}/${kind === 'redemption' ? '?status_only=true' : ''}`,
          {
            method: 'PUT',
            data: { id: code.id, status: 2 },
          }
        )
      }
    }
  }
}

async function consumeInvitation(
  page: Page,
  code: string,
  fixture: RegistrationFixture
): Promise<void> {
  const settings = await apiRequest<Option[]>(page, '/api/option/')
  const required = {
    RegisterEnabled: 'true',
    PasswordRegisterEnabled: 'true',
    InviteRegisterEnabled: 'true',
    EmailVerificationEnabled: 'false',
  }
  const original = settings.data!.filter((option) => option.key in required)
  expect(original).toHaveLength(4)
  try {
    for (const [key, value] of Object.entries(required)) {
      await apiRequest(page, '/api/option/', {
        method: 'PUT',
        data: { key, value },
      })
    }
    fixture.registrationAttempted = true
    await apiRequest(page, '/api/user/register', {
      method: 'POST',
      data: {
        username: fixture.username,
        password: fixture.password,
        invitation_code: code,
      },
    })
    const users = await apiRequest<{
      items: { id: number; username: string }[]
    }>(page, '/api/user/search', {
      params: { keyword: fixture.username },
    })
    const user = users.data!.items.find(
      (entry) => entry.username === fixture.username
    )
    expect(user).toBeDefined()
    fixture.userId = user!.id
  } finally {
    for (const option of original) {
      await apiRequest(page, '/api/option/', { method: 'PUT', data: option })
    }
  }
}

async function findFixtureUserId(
  page: Page,
  username: string
): Promise<number | undefined> {
  const users = await apiRequest<{
    items: { id: number; username: string }[]
  }>(page, '/api/user/search', {
    params: { keyword: username },
  })
  return users.data!.items.find((user) => user.username === username)?.id
}

async function deleteFixtureCodes(
  page: Page,
  fixture: CodeFixture,
  suffix: string
): Promise<void> {
  const ids = new Set(fixture.codes.map((code) => code.id))
  if (fixture.codes.length !== fixture.keys.length || ids.size === 0) {
    const listed = await apiRequest<{ items: CodeRecord[] }>(
      page,
      fixture.kind === 'redemption'
        ? '/api/redemption/search'
        : '/api/invitation/',
      { params: { p: 1, page_size: 100, keyword: `cc-${suffix}` } }
    )
    const fixtureNames = new Set([
      `cc-${suffix}`,
      ...['active', 'disabled', 'used', 'expired'].map(
        (state) => `cc-${suffix}-${state}`
      ),
    ])
    for (const code of listed.data!.items) {
      if (fixture.keys.includes(code.key) || fixtureNames.has(code.name)) {
        ids.add(code.id)
      }
    }
  }
  if (ids.size > 0) {
    await apiRequest(page, `/api/${fixture.kind}/batch`, {
      method: 'POST',
      data: { ids: [...ids] },
    })
  }
}

async function deleteFixtureUser(page: Page, userId: number): Promise<void> {
  const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
    method: 'POST',
    data: {
      scope: 'admin.user.delete',
      context: { user_id: userId },
      method: 'password',
      password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
    },
  })
  await apiRequest(page, `/api/user/${userId}`, {
    method: 'DELETE',
    headers: { 'X-Security-Proof': proof.data!.proof_token },
  })
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`code rows and status badges agree at ${width}px in ${theme} theme`, async ({
      page,
      browser,
    }, testInfo) => {
      test.setTimeout(180_000)
      await page.setViewportSize({ width, height: 1000 })
      await loginAsRoot(page)
      await apiRequest(page, '/api/option/payment_compliance', {
        method: 'POST',
        data: { confirmed: true },
      })
      const suffix = randomUUID().slice(0, 6)
      const fixtures: CodeFixture[] = []
      const registeredUser: RegistrationFixture = {
        username: `cc-user-${suffix}`,
        password: 'E2e-Code-Consistency-Passw0rd!',
        registrationAttempted: false,
      }
      let userContext:
        | Awaited<ReturnType<typeof browser.newContext>>
        | undefined
      try {
        await createCodeStates(page, suffix, fixtures)
        await consumeInvitation(page, fixtures[1].codes[2].key, registeredUser)
        userContext = await browser.newContext({
          locale: 'en-US',
          baseURL: new URL(page.url()).origin,
        })
        const userPage = await userContext.newPage()
        await loginAs(
          userPage,
          registeredUser.username,
          registeredUser.password
        )
        await apiRequest(userPage, '/api/user/topup', {
          method: 'POST',
          data: { key: fixtures[0].codes[2].key },
        })
        await page.addInitScript((selectedTheme) => {
          localStorage.setItem('newapi:theme:v1:mode', selectedTheme)
        }, theme)
        // Advance only the browser's displayed time. No sleeps or database fixture writes.
        await page.clock.setFixedTime(new Date(Date.now() + 600_000))
        const colors: { background: string; badge: string }[][] = []
        for (const fixture of fixtures) {
          await page.goto(`/${fixture.kind}-codes?filter=cc-${suffix}`)
          await expect(page.locator('html')).toHaveClass(
            new RegExp(`(^|\\s)${theme}(\\s|$)`)
          )
          await page.mouse.move(0, 0)
          const pageColors: { background: string; badge: string }[] = []
          for (const [index, label] of [
            'Unused',
            'Disabled',
            'Used',
            'Expired',
          ].entries()) {
            const code = fixture.codes[index]
            const row = page.getByRole(width === 375 ? 'group' : 'row', {
              name: `Details #${code.id}: ${code.name}`,
              exact: true,
            })
            await expect(row).toBeVisible()
            const badge = row
              .locator('[data-slot="status-badge"]')
              .filter({ hasText: new RegExp(`^${label}$`) })
            await expect(badge).toBeVisible()
            pageColors.push({
              background: await row.evaluate(
                (element) => getComputedStyle(element).backgroundColor
              ),
              badge: await badge.evaluate(
                (element) => getComputedStyle(element).color
              ),
            })
            if (index > 0)
              expect(pageColors[index].background).not.toBe(
                pageColors[0].background
              )
          }
          colors.push(pageColors)
          // Visibility alone permits opacity: 0 on AnimatedOutlet ancestors.
          // Wait for the real page/row entrance and finite CSS/WAAPI motion to
          // settle; never force styles or fast-forward production animations.
          const paintedRows = page.getByRole(width === 375 ? 'group' : 'row', {
            name: new RegExp(
              `^Details #\\d+: cc-${suffix}-(active|disabled|used|expired)$`
            ),
          })
          await expect
            .poll(
              () =>
                paintedRows.evaluateAll((rows) => {
                  if (rows.length !== 4) return false
                  const nodes = new Set<Element>()
                  for (const row of rows) {
                    const bounds = row.getBoundingClientRect()
                    if (bounds.width === 0 || bounds.height === 0) return false
                    for (
                      let node: Element | null = row;
                      node;
                      node = node.parentElement
                    ) {
                      const style = getComputedStyle(node)
                      if (
                        Number(style.opacity) < 0.999 ||
                        style.visibility !== 'visible' ||
                        style.display === 'none' ||
                        style.filter !== 'none'
                      )
                        return false
                      nodes.add(node)
                    }
                    for (const descendant of Array.from(
                      row.querySelectorAll('*')
                    )) {
                      nodes.add(descendant)
                    }
                  }
                  return [...nodes].every((node) =>
                    node.getAnimations().every((animation) => {
                      const endTime =
                        animation.effect?.getComputedTiming().endTime
                      const finite =
                        typeof endTime === 'number' && Number.isFinite(endTime)
                      return (
                        !finite ||
                        (!animation.pending &&
                          animation.playState !== 'running')
                      )
                    })
                  )
                }),
              {
                message: `${fixture.kind} code rows and their page ancestors are fully painted`,
              }
            )
            .toBe(true)
          await page.screenshot({
            path: testInfo.outputPath(
              `codes-${fixture.kind}-${width}-${theme}.png`
            ),
            fullPage: true,
          })
        }
        expect(colors[1]).toEqual(colors[0])

        for (const fixture of fixtures) {
          await page.goto(`/${fixture.kind}-codes?filter=cc-${suffix}`)
          const used = fixture.codes[2]
          const usedRow = page.getByRole(width === 375 ? 'group' : 'row', {
            name: 'Details #' + used.id + ': ' + used.name,
            exact: true,
          })
          await expect(
            usedRow.getByRole('button', { name: 'Edit', exact: true })
          ).toBeDisabled()
          await expect(
            usedRow.getByRole('button', { name: 'Enable', exact: true })
          ).toBeDisabled()
          // Edit and Enable/Disable live on inline icon buttons; Download
          // and Delete live in the row's overflow menu. Assert each action
          // only at its real position.
          await usedRow
            .getByRole('button', { name: 'Open menu', exact: true })
            .click()
          const usedMenu = page.getByRole('menu')
          await expect(
            usedMenu.getByRole('menuitem', { name: 'Download', exact: true })
          ).toBeEnabled()
          await expect(
            usedMenu.getByRole('menuitem', { name: 'Delete', exact: true })
          ).toBeEnabled()
          await page.keyboard.press('Escape')

          const expired = fixture.codes[3]
          const expiredRow = page.getByRole(width === 375 ? 'group' : 'row', {
            name: 'Details #' + expired.id + ': ' + expired.name,
            exact: true,
          })
          await expect(
            expiredRow.getByTitle('Expired', { exact: true })
          ).toBeVisible()
          await page.mouse.move(0, 0)
          const expiredColor = await expiredRow.evaluate(
            (element) => getComputedStyle(element).backgroundColor
          )
          await expect(
            expiredRow.getByRole('button', { name: 'Edit', exact: true })
          ).toBeEnabled()
          await expiredRow
            .getByRole('button', { name: 'Disable', exact: true })
            .click()
          await expect(
            expiredRow.getByTitle('Disabled', { exact: true })
          ).toBeVisible()
          await page.mouse.move(0, 0)
          await expect(expiredRow).toHaveCSS('background-color', expiredColor)
          await expect(
            expiredRow.getByRole('button', { name: 'Edit', exact: true })
          ).toBeEnabled()
          await expiredRow
            .getByRole('button', { name: 'Open menu', exact: true })
            .click()
          const expiredMenu = page.getByRole('menu')
          await expiredMenu
            .getByRole('menuitem', { name: 'Enable', exact: true })
            .click()
          await expect(
            expiredRow.getByTitle('Expired', { exact: true })
          ).toBeVisible()
          await page.mouse.move(0, 0)
          await expect(expiredRow).toHaveCSS('background-color', expiredColor)
          await expiredRow
            .getByRole('button', { name: 'Edit', exact: true })
            .click()
          const editDialog = page.getByRole('dialog', {
            name:
              fixture.kind === 'invitation'
                ? 'Edit invitation code'
                : 'Update Redemption Code',
            exact: true,
          })
          await expect(editDialog).toBeVisible()
          const edited = page.waitForResponse(
            (response) =>
              new URL(response.url()).pathname ===
                '/api/' + fixture.kind + '/' &&
              response.request().method() === 'PUT' &&
              !new URL(response.url()).searchParams.has('status_only')
          )
          if (fixture.kind === 'invitation') {
            await editDialog
              .getByLabel('Expiration time', { exact: true })
              .fill('')
            await editDialog
              .getByRole('button', { name: 'Save', exact: true })
              .click()
          } else {
            await editDialog
              .getByRole('button', { name: '1 Day', exact: true })
              .click()
            await editDialog
              .getByRole('button', { name: 'Save changes', exact: true })
              .click()
          }
          expect(
            ((await (await edited).json()) as { success: boolean }).success
          ).toBe(true)
          await expect(editDialog).toHaveCount(0)
          await expect(
            expiredRow.getByTitle('Unused', { exact: true })
          ).toBeVisible()

          const active = fixture.codes[0]
          const row = page.getByRole(width === 375 ? 'group' : 'row', {
            name: `Details #${active.id}: ${active.name}`,
            exact: true,
          })
          await expect(row.getByRole('button', { name: 'Edit' })).toBeVisible()
          await expect(
            row.getByRole('button', { name: /^.*•.*$/ })
          ).toBeVisible()
          await expect(
            row.getByRole('button', {
              name:
                fixture.kind === 'invitation'
                  ? 'Copy invitation code'
                  : 'Copy redemption code',
            })
          ).toBeVisible()
          if (width === 375) {
            await expect(row).toHaveJSProperty(
              'scrollWidth',
              await row.evaluate((element) => element.clientWidth)
            )
          }
          await row.getByRole('button', { name: 'Disable' }).click()
          await expect(row.getByTitle('Disabled')).toBeVisible()
          await expect(row.getByRole('button', { name: 'Edit' })).toBeEnabled()
          await row.getByRole('button', { name: 'Open menu' }).click()
          const menu = page.getByRole('menu')
          await expect(
            menu.getByRole('menuitem', { name: 'Enable' })
          ).toBeVisible()
          await menu.getByRole('menuitem', { name: 'Download' }).click()
          const exportDialog = page.getByRole('dialog', {
            name: 'Export codes',
          })
          await expect(exportDialog).toBeVisible()
          await exportDialog.getByRole('button', { name: 'Cancel' }).click()
          const checkbox = row.getByRole('checkbox')
          await checkbox.check()
          await expect(checkbox).toBeFocused()
          if (width === 375)
            await expect(row).toHaveAttribute('data-state', 'selected')
          const toolbar = page.getByRole('toolbar')
          await expect(toolbar).toBeVisible()
          const invitation = fixture.kind === 'invitation'
          const copyLabel = invitation
            ? 'Copy selected invitation codes'
            : 'Copy selected codes'
          const exportLabel = invitation
            ? 'Export selected invitation codes'
            : 'Export selected redemption codes'
          const deleteLabel = invitation
            ? 'Delete selected invitation codes'
            : 'Delete selected redemption codes'
          await expect(
            toolbar.getByRole('button', { name: copyLabel })
          ).toBeVisible()
          await toolbar.getByRole('button', { name: exportLabel }).click()
          await expect(exportDialog).toBeVisible()
          await expect(exportDialog).toContainText('1 selected codes')
          await exportDialog.getByRole('button', { name: 'Cancel' }).click()
          await toolbar.getByRole('button', { name: deleteLabel }).click()
          const confirmation = page.getByRole('alertdialog')
          await expect(confirmation).toBeVisible()
          await confirmation.getByRole('button', { name: 'Cancel' }).click()
          await expect(confirmation).toHaveCount(0)
          await expect(row).toBeVisible()
        }
      } finally {
        const failures: unknown[] = []
        for (const fixture of fixtures) {
          try {
            await deleteFixtureCodes(page, fixture, suffix)
          } catch (error) {
            failures.push(error)
          }
        }
        if (userContext) {
          try {
            await userContext.close()
          } catch (error) {
            failures.push(error)
          }
        }
        if (registeredUser.registrationAttempted) {
          try {
            const userId =
              registeredUser.userId ??
              (await findFixtureUserId(page, registeredUser.username))
            if (userId !== undefined) await deleteFixtureUser(page, userId)
          } catch (error) {
            failures.push(error)
          }
        }
        expect(failures).toEqual([])
      }
    })
  }
}
