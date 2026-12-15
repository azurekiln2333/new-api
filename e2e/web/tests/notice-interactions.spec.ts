import { createHash } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SystemOption = { key: string; value: string }
type AnnouncementStatsMap = Record<
  string,
  { reads: number; likes: number; liked_by_me: boolean }
>
type NoticeStats = {
  notice_hash: string
  reads: number
  likes: number
  read_by_me: boolean
  liked_by_me: boolean
}

for (const width of [1440, 375]) {
  test(`announcement keyboard actions keep reads, likes and details independent at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    await loginAsRoot(page)
    const options = await apiRequest<SystemOption[]>(page, '/api/option/')
    const listOption = options.data?.find(
      (option) => option.key === 'console_setting.announcements'
    )
    const enabledOption = options.data?.find(
      (option) => option.key === 'console_setting.announcements_enabled'
    )
    if (!listOption || !enabledOption) {
      throw new Error('Announcement options are missing')
    }
    const originalItems: Record<string, unknown>[] = JSON.parse(listOption.value || '[]')
    expect(Array.isArray(originalItems)).toBe(true)
    expect(originalItems.length).toBeLessThan(100)
    const id = Date.now()
    expect(originalItems.some((item) => item.id === id)).toBe(false)
    const item = {
      id,
      content: `Keyboard announcement ${id}`,
      extra: `Keyboard announcement details ${id}`,
      publishDate: new Date(id).toISOString(),
      type: 'default',
    }
    let published = false

    try {
      await apiRequest(page, '/api/option/batch', {
        method: 'PUT',
        data: {
          options: [
            { key: listOption.key, value: JSON.stringify([item, ...originalItems]) },
            { key: enabledOption.key, value: true },
          ],
        },
      })
      published = true
      await page.goto('/dashboard/overview')
      const openDetails = page.getByRole('button', {
        name: new RegExp(`^${item.content}`),
      })
      const row = openDetails.locator('..')
      const dialog = page.getByRole('dialog', {
        name: 'Announcement Details',
        exact: true,
      })
      const like = row.getByRole('button', { name: 'Like announcement', exact: true })
      const unlike = row.getByRole('button', { name: 'Unlike announcement', exact: true })
      await expect(openDetails).toBeVisible()
      await expect(like).toBeEnabled()
      await like.focus()
      await like.press('Enter')
      await expect(unlike).toHaveAttribute('aria-pressed', 'true')
      await expect(unlike).toHaveText('1')
      await expect(unlike).toBeEnabled()
      await expect(row.getByRole('img', { name: 'Reads: 0', exact: true })).toBeVisible()
      await expect(dialog).not.toBeVisible()
      const likedBeforeReading = await apiRequest<AnnouncementStatsMap>(
        page,
        '/api/announcements/stats'
      )
      expect(likedBeforeReading.data?.[id]).toEqual({
        reads: 0,
        likes: 1,
        liked_by_me: true,
      })

      await openDetails.focus()
      await openDetails.press('Space')
      await expect(dialog).toBeVisible()
      await expect(dialog.getByText(item.extra, { exact: true })).toBeVisible()
      await expect(dialog.getByRole('img', { name: 'Reads: 1', exact: true })).toBeVisible()
      await expect(dialog.getByRole('button', { name: 'Unlike announcement', exact: true })).toHaveText('1')
      const bounds = await dialog.boundingBox()
      expect(bounds).not.toBeNull()
      if (!bounds) throw new Error('Announcement details have no visible bounds')
      expect(bounds.x).toBeGreaterThanOrEqual(0)
      expect(bounds.x + bounds.width).toBeLessThanOrEqual(width)
      await page.keyboard.press('Escape')
      await expect(dialog).not.toBeVisible()

      await page.reload()
      await expect(row.getByRole('img', { name: 'Reads: 1', exact: true })).toBeVisible()
      await expect(unlike).toHaveAttribute('aria-pressed', 'true')
      await expect(unlike).toHaveText('1')
      await expect(unlike).toBeEnabled()
      await unlike.focus()
      await unlike.press('Space')
      await expect(like).toHaveAttribute('aria-pressed', 'false')
      await expect(like).toHaveText('0')
      await expect(like).toBeEnabled()
      await expect(row.getByRole('img', { name: 'Reads: 1', exact: true })).toBeVisible()
      await expect(dialog).not.toBeVisible()

      const trigger = page.getByRole('button', { name: 'Notifications', exact: true })
      await trigger.focus()
      await trigger.press('Enter')
      await expect(trigger).toHaveAttribute('aria-expanded', 'true')
      await expect(page.getByRole('tab', { name: 'Timeline', exact: true })).toHaveAttribute('aria-selected', 'true')
      const timeline = page.getByRole('tabpanel', { name: 'Timeline', exact: true })
      await expect(timeline.getByText(item.content, { exact: true })).toBeVisible()
      const timelineItem = timeline.locator('.py-3').filter({
        has: page.getByText(item.content, { exact: true }),
      })
      const details = timelineItem.getByRole('button', {
        name: 'Click for details',
        exact: true,
      })
      await expect(details).toHaveAttribute('aria-haspopup', 'dialog')
      await details.focus()
      const [repeatedRead] = await Promise.all([
        page.waitForResponse((response) =>
          new URL(response.url()).pathname === `/api/announcements/${id}/read` &&
          response.request().method() === 'POST'
        ),
        details.press('Enter'),
      ])
      expect(repeatedRead.ok()).toBe(true)
      expect(await repeatedRead.json()).toMatchObject({
        success: true,
        data: { reads: 1, likes: 0, liked_by_me: false },
      })
      await expect(dialog).toBeVisible()
      await expect(dialog.getByText(item.extra, { exact: true })).toBeVisible()
      await expect(dialog.getByRole('img', { name: 'Reads: 1', exact: true })).toBeVisible()
      await expect(dialog.getByRole('button', { name: 'Like announcement', exact: true })).toHaveText('0')
      const persisted = await apiRequest<AnnouncementStatsMap>(page, '/api/announcements/stats')
      expect(persisted.data?.[id]).toEqual({ reads: 1, likes: 0, liked_by_me: false })
      await page.keyboard.press('Escape')
      await expect(dialog).not.toBeVisible()
      await expect(trigger).toBeEnabled()
    } finally {
      try {
        if (published) {
          await apiRequest(page, `/api/announcements/${id}/like`, { method: 'DELETE' })
        }
      } finally {
        await apiRequest(page, '/api/option/batch', {
          method: 'PUT',
          data: { options: [listOption, enabledOption] },
        })
        const restored = await apiRequest<SystemOption[]>(page, '/api/option/')
        for (const original of [listOption, enabledOption]) {
          expect(restored.data?.find((option) => option.key === original.key)).toEqual(original)
        }
      }
    }
  })
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test.skip(`Notice read and like stay revision-bound with pinned controls at ${width}px in ${theme}`, async ({ page }, testInfo) => {
      // Backend integration gate: remove skip only after the real M2e stats/read/
      // like routes, authorization, persistence and database matrix are ready.
      test.setTimeout(180_000)
      const height = width === 375 ? 740 : 1000
      await page.setViewportSize({ width, height })
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' })
      await loginAsRoot(page)
      const options = await apiRequest<SystemOption[]>(page, '/api/option/')
      const original = options.data?.find((option) => option.key === 'Notice')
      // ThemeSettings is a validation key, not a seeded option row, so a fresh
      // site has nothing to restore. Only restore what this test actually read.
      const storedTheme = options.data?.find(
        (option) => option.key === 'ThemeSettings'
      )
      if (!original) throw new Error('Notice option is missing')
      const runId = Date.now()
      const cachedTitle = `Cached notice A ${runId}`
      const publishedTitle = `Published notice B ${runId}`
      const paragraphs = Array.from(
        { length: 40 },
        (_, index) => `Notice paragraph ${index + 1}: read the full update.`
      ).join('\n\n')
      const cachedBody = `${cachedTitle}\n\n${paragraphs}`
      const publishedBody = `${publishedTitle}\n\n${paragraphs}`
      const publishedHash = createHash('sha256').update(publishedBody, 'utf8').digest('hex')
      const writes: { path: string; hash: string }[] = []
      page.on('request', (request) => {
        const path = new URL(request.url()).pathname
        if (
          /^\/api\/notice\/(?:read|like)$/.test(path) &&
          ['POST', 'DELETE'].includes(request.method())
        ) {
          writes.push({ path, hash: request.postDataJSON().notice_hash })
        }
      })
      let likedByTest = false
      let noticeHash: string | undefined

      // Only touch a ThemeSettings row that already exists. A fresh site has
      // none, and writing one would persist a site-wide global theme; the
      // local preference below already pins light/dark for this page.
      const themeOption = storedTheme
        ? {
            key: 'ThemeSettings',
            value: JSON.stringify({
              ...JSON.parse(storedTheme.value || '{}'),
              mode: theme,
            }),
          }
        : undefined

      try {
        await apiRequest(page, '/api/option/batch', {
          method: 'PUT',
          data: {
            options: [
              { key: 'Notice', value: cachedBody },
              ...(themeOption ? [themeOption] : []),
            ],
          },
        })
        await page.addInitScript((mode) => {
          window.localStorage.setItem('newapi:theme:v1:mode', mode)
        }, theme)
        const bodyCached = page.waitForResponse((response) =>
          new URL(response.url()).pathname === '/api/notice' &&
          response.request().method() === 'GET' &&
          response.ok()
        )
        await page.goto('/dashboard/overview')
        expect(await (await bodyCached).json()).toMatchObject({ success: true, data: cachedBody })
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))

        // Publish B after the real page cached A, without reloading or replacing
        // any response. Opening Notice must reject B's stats for the old body.
        await apiRequest(page, '/api/option/', {
          method: 'PUT',
          data: { key: 'Notice', value: publishedBody },
        })
        const trigger = page.getByRole('button', { name: 'Notifications', exact: true })
        await trigger.focus()
        await trigger.press('Enter')
        await page.getByRole('tab', { name: 'Notice', exact: true }).click()
        const region = page.getByRole('region', { name: 'Notice content', exact: true })
        const activity = page.getByRole('group', { name: 'Notice activity', exact: true })
        const close = page.getByRole('button', { name: 'Close', exact: true })
        await expect(region.getByText(cachedTitle, { exact: true })).toBeVisible()
        await expect(activity.getByText('Notice activity is unavailable', { exact: true })).toBeVisible()
        await expect(activity.getByRole('img', { name: /^Reads:/ })).toHaveCount(0)
        await expect(activity.getByRole('button', { name: 'Like notice', exact: true })).toHaveCount(0)
        expect(writes).toEqual([])
        const current = await apiRequest<NoticeStats>(page, '/api/notice/stats')
        expect(current.data).toEqual({
          notice_hash: publishedHash,
          reads: 0,
          likes: 0,
          read_by_me: false,
          liked_by_me: false,
        })
        const [refreshedBody] = await Promise.all([
          page.waitForResponse((response) =>
            new URL(response.url()).pathname === '/api/notice' &&
            response.request().method() === 'GET' &&
            response.ok()
          ),
          activity.getByRole('button', { name: 'Retry', exact: true }).click(),
        ])
        expect(await refreshedBody.json()).toMatchObject({ success: true, data: publishedBody })
        await expect(region.getByText(publishedTitle, { exact: true })).toBeVisible()
        await expect(region.getByText(cachedTitle, { exact: true })).toHaveCount(0)
        await expect(activity.getByText('Notice activity is unavailable', { exact: true })).toHaveCount(0)
        await expect(activity.getByRole('img', { name: 'Reads: 0', exact: true })).toBeVisible()
        const like = activity.getByRole('button', { name: 'Like notice', exact: true })
        await expect(like).toHaveAttribute('aria-pressed', 'false')
        await expect(region.getByRole('group', { name: 'Notice activity' })).toHaveCount(0)
        expect(writes).toEqual([])
        noticeHash = publishedHash
        const activityBefore = await activity.boundingBox()
        const closeBefore = await close.boundingBox()
        if (!activityBefore || !closeBefore) throw new Error('Notice controls have no visible bounds')
        expect(activityBefore.y + activityBefore.height).toBeLessThanOrEqual(closeBefore.y)
        expect(closeBefore.y + closeBefore.height).toBeLessThanOrEqual(height)
        await page.screenshot({
          path: testInfo.outputPath(`notice-unread-${width}-${theme}.png`),
          animations: 'disabled',
        })

        await like.focus()
        const [liked] = await Promise.all([
          page.waitForResponse((response) =>
            new URL(response.url()).pathname === '/api/notice/like' &&
            response.request().method() === 'POST'
          ),
          like.press('Enter'),
        ])
        expect(liked.request().postDataJSON()).toEqual({ notice_hash: publishedHash })
        expect(await liked.json()).toMatchObject({
          success: true,
          data: { notice_hash: publishedHash, reads: 0, likes: 1, read_by_me: false, liked_by_me: true },
        })
        const unlike = activity.getByRole('button', { name: 'Unlike notice', exact: true })
        await expect(unlike).toHaveAttribute('aria-pressed', 'true')
        await expect(unlike).toBeEnabled()
        likedByTest = true
        const beforeScroll = await apiRequest<NoticeStats>(page, '/api/notice/stats')
        expect(beforeScroll.data).toMatchObject({ reads: 0, likes: 1, read_by_me: false, liked_by_me: true })

        await region.focus()
        const [read] = await Promise.all([
          page.waitForResponse((response) =>
            new URL(response.url()).pathname === '/api/notice/read' &&
            response.request().method() === 'POST'
          ),
          region.press('Control+End'),
        ])
        expect(read.request().postDataJSON()).toEqual({ notice_hash: publishedHash })
        expect(await read.json()).toMatchObject({
          success: true,
          data: { notice_hash: publishedHash, reads: 1, likes: 1, read_by_me: true, liked_by_me: true },
        })
        await expect(activity.getByRole('img', { name: 'Reads: 1', exact: true })).toBeVisible()
        await expect(activity.getByText('Notice read', { exact: true })).toBeVisible()
        await expect(activity).toHaveAttribute('aria-busy', 'false')
        const activityAfter = await activity.boundingBox()
        const closeAfter = await close.boundingBox()
        if (!activityAfter || !closeAfter) throw new Error('Pinned Notice controls disappeared')
        expect(Math.abs(activityAfter.y - activityBefore.y)).toBeLessThanOrEqual(1)
        expect(activityAfter.y + activityAfter.height).toBeLessThanOrEqual(closeAfter.y)
        expect(closeAfter.y + closeAfter.height).toBeLessThanOrEqual(height)
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
        await page.screenshot({
          path: testInfo.outputPath(`notice-read-${width}-${theme}.png`),
          animations: 'disabled',
        })
        await close.click()
        await expect(trigger).toHaveAttribute('aria-expanded', 'false')

        await trigger.click()
        await page.getByRole('tab', { name: 'Notice', exact: true }).click()
        const persistedUnlike = activity.getByRole('button', { name: 'Unlike notice', exact: true })
        await expect(persistedUnlike).toHaveAttribute('aria-pressed', 'true')
        await expect(activity.getByText('Notice read', { exact: true })).toBeVisible()
        await expect(persistedUnlike).toBeEnabled()
        await region.focus()
        await region.press('Control+End')
        await persistedUnlike.focus()
        const [unliked] = await Promise.all([
          page.waitForResponse((response) =>
            new URL(response.url()).pathname === '/api/notice/like' &&
            response.request().method() === 'DELETE'
          ),
          persistedUnlike.press('Space'),
        ])
        expect(unliked.request().postDataJSON()).toEqual({ notice_hash: publishedHash })
        expect(await unliked.json()).toMatchObject({
          success: true,
          data: { notice_hash: publishedHash, reads: 1, likes: 0, read_by_me: true, liked_by_me: false },
        })
        await expect(like).toHaveAttribute('aria-pressed', 'false')
        await expect(like).toHaveText('0')
        await expect(like).toBeEnabled()
        likedByTest = false
        await expect(activity.getByText('Notice read', { exact: true })).toBeVisible()
        expect(writes.filter((write) => write.path === '/api/notice/read')).toHaveLength(1)
        await close.click()
        await page.reload()
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))
        await trigger.click()
        await page.getByRole('tab', { name: 'Notice', exact: true }).click()
        await expect(activity.getByRole('img', { name: 'Reads: 1', exact: true })).toBeVisible()
        await expect(like).toHaveAttribute('aria-pressed', 'false')
        await expect(activity.getByText('Notice read', { exact: true })).toBeVisible()
        const readWithoutLike = await apiRequest<NoticeStats>(page, '/api/notice/stats')
        expect(readWithoutLike.data).toEqual({
          notice_hash: publishedHash,
          reads: 1,
          likes: 0,
          read_by_me: true,
          liked_by_me: false,
        })
        await close.click()

        const revisedTitle = `Revised notice C ${runId}`
        await apiRequest(page, '/api/option/', {
          method: 'PUT',
          data: { key: 'Notice', value: `${revisedTitle}\n\n${paragraphs}` },
        })
        await page.reload()
        await trigger.click()
        await page.getByRole('tab', { name: 'Notice', exact: true }).click()
        await expect(region.getByText(revisedTitle, { exact: true })).toBeVisible()
        await expect(activity.getByRole('img', { name: 'Reads: 0', exact: true })).toBeVisible()
        await expect(like).toHaveAttribute('aria-pressed', 'false')
        await expect(like).toHaveText('0')
        await expect(activity.getByText('Notice read', { exact: true })).toHaveCount(0)
        const revised = await apiRequest<NoticeStats>(page, '/api/notice/stats')
        if (!revised.data) throw new Error('Revised notice statistics are missing')
        expect(revised.data).toMatchObject({ reads: 0, likes: 0, read_by_me: false, liked_by_me: false })
        expect(revised.data.notice_hash).toMatch(/^[a-f0-9]{64}$/)
        expect(revised.data.notice_hash).not.toBe(publishedHash)
        await region.focus()
        const [revisedRead] = await Promise.all([
          page.waitForResponse((response) =>
            new URL(response.url()).pathname === '/api/notice/read' &&
            response.request().method() === 'POST'
          ),
          region.press('Control+End'),
        ])
        expect(revisedRead.request().postDataJSON()).toEqual({ notice_hash: revised.data.notice_hash })
        expect(revisedRead.ok()).toBe(true)
        expect(await revisedRead.json()).toMatchObject({
          success: true,
          data: { notice_hash: revised.data.notice_hash, reads: 1, likes: 0, read_by_me: true, liked_by_me: false },
        })
        await expect(activity.getByRole('img', { name: 'Reads: 1', exact: true })).toBeVisible()
        await expect(activity.getByText('Notice read', { exact: true })).toBeVisible()
        expect(writes.filter((write) => write.path === '/api/notice/read').map((write) => write.hash)).toEqual([
          publishedHash,
          revised.data.notice_hash,
        ])
      } finally {
        try {
          if (likedByTest && noticeHash) {
            await apiRequest(page, '/api/notice/like', { method: 'DELETE', data: { notice_hash: noticeHash } })
          }
        } finally {
          const restorable = storedTheme ? [original, storedTheme] : [original]
          await apiRequest(page, '/api/option/batch', {
            method: 'PUT',
            data: { options: restorable },
          })
          const restored = await apiRequest<SystemOption[]>(page, '/api/option/')
          for (const option of restorable) {
            expect(restored.data?.find((entry) => entry.key === option.key)).toEqual(option)
          }
        }
      }
    })
  }
}
