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

test.skip(
  'Notice read and like stay revision-bound and the activity bar stays pinned above Close',
  async ({ page }) => {
    // Integration gate: remove skip only after the M2e stats/write backend and
    // the authorized NotificationPopover host import have both landed.
    await loginAsRoot(page)
    const options = await apiRequest<SystemOption[]>(page, '/api/option/')
    const original = options.data?.find((option) => option.key === 'Notice')
    if (!original) throw new Error('Notice option is missing')
    const runId = Date.now()
    const longNotice = [
      `Notice revision ${runId}`,
      ...Array.from(
        { length: 40 },
        (_, index) => `Notice paragraph ${index + 1}: read the full update.`
      ),
    ].join('\n\n')
    let likedByTest = false
    let noticeHash: string | undefined

    try {
      await apiRequest(page, '/api/option/', {
        method: 'PUT',
        data: { key: 'Notice', value: longNotice },
      })
      await page.goto('/dashboard/overview')
      await page.getByRole('button', { name: 'Notifications' }).click()
      await page.getByRole('tab', { name: 'Notice', exact: true }).click()

      const region = page.getByRole('region', { name: 'Notice content' })
      const activity = page.getByRole('group', { name: 'Notice activity' })
      const like = activity.getByRole('button', { name: 'Like notice' })
      await expect(region).toBeVisible()
      await expect(activity).toBeVisible()
      await expect(like).toHaveAttribute('aria-pressed', 'false')
      await expect(region.getByRole('group', { name: 'Notice activity' })).toHaveCount(0)
      const initial = await apiRequest<NoticeStats>(page, '/api/notice/stats')
      expect(initial.data).toMatchObject({
        reads: 0,
        likes: 0,
        read_by_me: false,
        liked_by_me: false,
      })
      noticeHash = initial.data?.notice_hash
      expect(noticeHash).toMatch(/^[a-f0-9]{64}$/)
      await like.focus()
      await like.press('Enter')
      const unlike = activity.getByRole('button', { name: 'Unlike notice' })
      await expect(unlike).toHaveAttribute('aria-pressed', 'true')
      await expect(unlike).toBeEnabled()
      likedByTest = true
      const beforeScroll = await apiRequest<NoticeStats>(page, '/api/notice/stats')
      expect(beforeScroll.data).toMatchObject({ read_by_me: false, liked_by_me: true })

      await region.focus()
      await region.press('Control+End')
      await expect.poll(async () => {
        const response = await apiRequest<NoticeStats>(page, '/api/notice/stats')
        return response.data?.read_by_me
      }).toBe(true)

      const pinnedReads = activity.getByRole('img', { name: /^Reads:/ })
      await expect(pinnedReads).toBeVisible()
      const close = page.getByRole('button', { name: 'Close', exact: true })
      await expect(close).toBeVisible()
      const activityBox = await activity.boundingBox()
      const closeBox = await close.boundingBox()
      expect(activityBox).not.toBeNull()
      expect(closeBox).not.toBeNull()
      if (!activityBox || !closeBox) throw new Error('Notice controls have no visible bounds')
      expect(activityBox.y + activityBox.height).toBeLessThanOrEqual(closeBox.y)
      await close.click()

      await page.getByRole('button', { name: 'Notifications' }).click()
      await page.getByRole('tab', { name: 'Notice', exact: true }).click()
      const persistedUnlike = page.getByRole('button', { name: 'Unlike notice' })
      await expect(persistedUnlike).toHaveAttribute('aria-pressed', 'true')
      await expect(page.getByText('Notice read', { exact: true })).toBeVisible()
      await expect(persistedUnlike).toBeEnabled()
      await persistedUnlike.focus()
      await persistedUnlike.press('Space')
      const clearedLike = activity.getByRole('button', { name: 'Like notice' })
      await expect(clearedLike).toHaveAttribute('aria-pressed', 'false')
      await expect(clearedLike).toHaveText('0')
      await expect(clearedLike).toBeEnabled()
      likedByTest = false
      await expect(page.getByText('Notice read', { exact: true })).toBeVisible()
      const readWithoutLike = await apiRequest<NoticeStats>(page, '/api/notice/stats')
      expect(readWithoutLike.data).toMatchObject({
        notice_hash: noticeHash,
        reads: 1,
        likes: 0,
        read_by_me: true,
        liked_by_me: false,
      })
      await close.click()

      const revisedTitle = `Revised notice ${runId}`
      await apiRequest(page, '/api/option/', {
        method: 'PUT',
        data: { key: 'Notice', value: `${revisedTitle}\n\n${longNotice}` },
      })
      await page.reload()
      await page.getByRole('button', { name: 'Notifications' }).click()
      await page.getByRole('tab', { name: 'Notice', exact: true }).click()
      await expect(region.getByText(revisedTitle, { exact: true })).toBeVisible()
      await expect(activity.getByRole('img', { name: 'Reads: 0', exact: true })).toBeVisible()
      await expect(clearedLike).toHaveAttribute('aria-pressed', 'false')
      await expect(clearedLike).toHaveText('0')
      await expect(page.getByText('Notice read', { exact: true })).toHaveCount(0)
      const revised = await apiRequest<NoticeStats>(page, '/api/notice/stats')
      if (!revised.data) throw new Error('Revised notice statistics are missing')
      expect(revised.data).toMatchObject({
        reads: 0,
        likes: 0,
        read_by_me: false,
        liked_by_me: false,
      })
      expect(revised.data.notice_hash).toMatch(/^[a-f0-9]{64}$/)
      expect(revised.data.notice_hash).not.toBe(noticeHash)
      await region.focus()
      const [revisedRead] = await Promise.all([
        page.waitForResponse((response) =>
          new URL(response.url()).pathname === '/api/notice/read' &&
          response.request().method() === 'POST'
        ),
        region.press('Control+End'),
      ])
      expect(revisedRead.request().postDataJSON()).toEqual({
        notice_hash: revised.data.notice_hash,
      })
      expect(revisedRead.ok()).toBe(true)
      expect(await revisedRead.json()).toMatchObject({
        success: true,
        data: {
          notice_hash: revised.data.notice_hash,
          reads: 1,
          likes: 0,
          read_by_me: true,
          liked_by_me: false,
        },
      })
      await expect(activity.getByRole('img', { name: 'Reads: 1', exact: true })).toBeVisible()
      await expect(page.getByText('Notice read', { exact: true })).toBeVisible()
    } finally {
      try {
        if (likedByTest && noticeHash) {
          await apiRequest(page, '/api/notice/like', {
            method: 'DELETE',
            data: { notice_hash: noticeHash },
          })
        }
      } finally {
        await apiRequest(page, '/api/option/', {
          method: 'PUT',
          data: { key: 'Notice', value: original.value },
        })
        const restored = await apiRequest<SystemOption[]>(page, '/api/option/')
        expect(restored.data?.find((option) => option.key === 'Notice')).toEqual(original)
      }
    }
  }
)
