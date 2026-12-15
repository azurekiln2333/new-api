import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SystemOption = { key: string; value: string }
type Announcement = {
  id: number
  content: string
  publishDate: string
  type: string
  extra: string
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark']) {
    test(`unified notice settings preserve both editors and resize long content at ${width}px in ${theme}`, async ({ page }) => {
      test.setTimeout(120_000)
      await loginAsRoot(page)
      await page.setViewportSize({ width, height: 900 })
      const response = await apiRequest<SystemOption[]>(page, '/api/option/')
      const keys = ['Notice', 'console_setting.announcements', 'console_setting.announcements_enabled']
      const original = response.data?.filter((option) => keys.includes(option.key))
      if (!original || original.length !== keys.length) {
        throw new Error('Notice and announcement options are missing')
      }
      const announcement: Announcement = {
        id: 1,
        content: 'M2c original list announcement',
        publishDate: '2026-12-12T00:00:00Z',
        type: 'default',
        extra: 'Existing list details',
      }
      const initialNotice = '# M2c original pop-up notice'
      const updatedNotice = '# M2c saved pop-up notice\n\nMarkdown content stays intact.'
      const updatedContent = 'M2c saved list announcement'
      const addedContent = 'M2c temporary list announcement'

      try {
        await apiRequest(page, '/api/option/batch', {
          method: 'PUT',
          data: { options: [
            { key: 'Notice', value: initialNotice },
            { key: 'console_setting.announcements', value: JSON.stringify([announcement]) },
            { key: 'console_setting.announcements_enabled', value: true },
          ] },
        })
        await page.goto('/system-settings/site/notice?from=bookmark#configuration')
        await expect(page).toHaveURL(/\/system-settings\/content\/announcements\?from=bookmark#configuration$/)
        await page.evaluate((value) => {
          document.documentElement.classList.remove('light', 'dark')
          document.documentElement.classList.add(value)
        }, theme)
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))
        await expect(page.getByRole('heading', { name: 'Announcements', exact: true })).toBeVisible()
        const noticeHeading = page.getByRole('heading', { name: 'Site Pop-up Notice', exact: true })
        const listHeading = page.getByRole('heading', { name: 'Announcement List', exact: true })
        await expect(noticeHeading).toBeVisible()
        await expect(listHeading).toBeVisible()
        const notice = page.getByRole('textbox', { name: 'Announcement content', exact: true })
        await expect(notice).toHaveValue(initialNotice)
        const initialHeight = await notice.evaluate((element) => element.getBoundingClientRect().height)
        expect(initialHeight).toBeGreaterThanOrEqual(240)
        await notice.fill(Array.from({ length: 80 }, (_, index) => `Notice paragraph ${index + 1}: long editable content`).join('\n'))
        await expect.poll(() => notice.evaluate((element) => element.getBoundingClientRect().height)).toBeGreaterThan(initialHeight)
        await expect.poll(() => notice.evaluate((element) => element.getBoundingClientRect().height <= innerHeight * 0.7 + 1)).toBe(true)
        await expect.poll(() => notice.evaluate((element) => element.scrollHeight > element.clientHeight)).toBe(true)
        await expect(notice).toBeFocused()
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
        await notice.scrollIntoViewIfNeeded()
        await page.screenshot({ path: test.info().outputPath(`unified-notices-long-${width}-${theme}.png`), animations: 'disabled' })
        await notice.fill('Short notice')
        await expect.poll(() => notice.evaluate((element) => element.getBoundingClientRect().height)).toBe(240)
        await notice.fill(updatedNotice)

        const originalRow = page.getByRole('row').filter({ hasText: announcement.content })
        await originalRow.getByRole('button', { name: 'Edit', exact: true }).click()
        const edit = page.getByRole('dialog', { name: 'Edit Announcement', exact: true })
        await edit.getByRole('textbox', { name: 'Content', exact: true }).fill(updatedContent)
        await edit.getByRole('button', { name: 'Update', exact: true }).click()
        await expect(edit).not.toBeVisible()
        const saveList = page.getByRole('button', { name: 'Save Settings', exact: true })
        const listSaved = page.waitForResponse((result) =>
          new URL(result.url()).pathname === '/api/option/' &&
          result.request().method() === 'PUT' &&
          result.request().postDataJSON()?.key === 'console_setting.announcements'
        )
        await saveList.click()
        expect(await (await listSaved).json()).toMatchObject({ success: true })
        await expect(saveList).toBeDisabled()
        await expect(notice).toHaveValue(updatedNotice)
        const afterList = await apiRequest<SystemOption[]>(page, '/api/option/')
        expect(afterList.data?.find((option) => option.key === 'Notice')?.value).toBe(initialNotice)
        expect(JSON.parse(afterList.data?.find((option) => option.key === 'console_setting.announcements')?.value ?? 'null')).toEqual([
          { ...announcement, content: updatedContent },
        ])

        const saveNotice = page.getByRole('button', { name: 'Save notice', exact: true })
        const noticeSaved = page.waitForResponse((result) =>
          new URL(result.url()).pathname === '/api/option/' &&
          result.request().method() === 'PUT' &&
          result.request().postDataJSON()?.key === 'Notice'
        )
        await saveNotice.focus()
        await page.keyboard.press('Enter')
        expect(await (await noticeSaved).json()).toMatchObject({ success: true })
        await expect(saveNotice).toBeEnabled()
        const enabled = page.getByRole('switch')
        const enabledSaved = page.waitForResponse((result) =>
          new URL(result.url()).pathname === '/api/option/' &&
          result.request().method() === 'PUT' &&
          result.request().postDataJSON()?.key === 'console_setting.announcements_enabled'
        )
        await enabled.click()
        expect(await (await enabledSaved).json()).toMatchObject({ success: true })
        await expect(enabled).not.toBeChecked()
        await expect(enabled).not.toHaveAttribute('aria-disabled', 'true')
        await page.reload()
        await expect(notice).toHaveValue(updatedNotice)
        await expect(page.getByRole('row').filter({ hasText: updatedContent })).toBeVisible()
        await expect(enabled).not.toBeChecked()
        await expect(saveList).toBeDisabled()

        // Persist the existing create/delete flows independently; adding and
        // deleting in one draft would not prove either storage operation.
        await page.getByRole('button', { name: 'Add Announcement', exact: true }).click()
        const add = page.getByRole('dialog', { name: 'Add Announcement', exact: true })
        await add.getByRole('textbox', { name: 'Content', exact: true }).fill(addedContent)
        await add.getByRole('button', { name: 'Add', exact: true }).click()
        await expect(add).not.toBeVisible()
        const addedRow = page.getByRole('row').filter({ hasText: addedContent })
        await expect(addedRow).toBeVisible()
        const additionSaved = page.waitForResponse((result) =>
          new URL(result.url()).pathname === '/api/option/' &&
          result.request().method() === 'PUT' &&
          result.request().postDataJSON()?.key === 'console_setting.announcements'
        )
        await saveList.click()
        expect(await (await additionSaved).json()).toMatchObject({ success: true })
        await expect(saveList).toBeDisabled()
        await page.reload()
        await expect(addedRow).toBeVisible()
        await expect(notice).toHaveValue(updatedNotice)
        const withAddition = await apiRequest<SystemOption[]>(page, '/api/option/')
        const addedAnnouncements = JSON.parse(withAddition.data?.find((option) => option.key === 'console_setting.announcements')?.value ?? 'null') as Announcement[]
        expect(addedAnnouncements).toHaveLength(2)
        const addedContents = addedAnnouncements.map((item) => item.content)
        expect(addedContents.sort()).toEqual([addedContent, updatedContent].sort())
        await addedRow.getByRole('button', { name: 'Open menu', exact: true }).click()
        await page.getByRole('menuitem', { name: 'Delete', exact: true }).click()
        const confirm = page.getByRole('alertdialog', { name: 'Are you sure?', exact: true })
        await confirm.getByRole('button', { name: 'Delete', exact: true }).click()
        await expect(addedRow).toHaveCount(0)
        const deletionSaved = page.waitForResponse((result) =>
          new URL(result.url()).pathname === '/api/option/' &&
          result.request().method() === 'PUT' &&
          result.request().postDataJSON()?.key === 'console_setting.announcements'
        )
        await saveList.click()
        expect(await (await deletionSaved).json()).toMatchObject({ success: true })
        await expect(saveList).toBeDisabled()
        await page.reload()
        await expect(addedRow).toHaveCount(0)
        await expect(page.getByRole('row').filter({ hasText: updatedContent })).toBeVisible()
        const saved = await apiRequest<SystemOption[]>(page, '/api/option/')
        expect(saved.data?.find((option) => option.key === 'Notice')?.value).toBe(updatedNotice)
        expect(saved.data?.find((option) => option.key === 'console_setting.announcements_enabled')?.value).toBe('false')
        expect(JSON.parse(saved.data?.find((option) => option.key === 'console_setting.announcements')?.value ?? 'null')).toEqual([
          { ...announcement, content: updatedContent },
        ])

        await page.keyboard.press('Control+k')
        await expect(page.getByRole('option', { name: 'Site & Branding System Notice', exact: true })).toHaveCount(0)
        await page.getByRole('option', { name: 'Console Content Announcements', exact: true }).click()
        await expect(noticeHeading).toBeVisible()
        await expect(listHeading).toBeVisible()
        await page.evaluate((value) => {
          document.documentElement.classList.remove('light', 'dark')
          document.documentElement.classList.add(value)
        }, theme)
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
        await page.screenshot({ path: test.info().outputPath(`unified-notices-saved-${width}-${theme}.png`), animations: 'disabled' })
      } finally {
        await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options: original } })
        const restored = await apiRequest<SystemOption[]>(page, '/api/option/')
        for (const option of original) {
          expect(restored.data?.find((item) => item.key === option.key)).toEqual(option)
        }
      }
    })
  }
}
