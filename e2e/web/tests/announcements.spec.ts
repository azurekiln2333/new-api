import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SystemOption = { key: string; value: string }
type AnnouncementStatsMap = Record<
  string,
  { reads: number; likes: number; liked_by_me: boolean }
>

test('announcement details record one read and likes survive reloads', async ({
  page,
}) => {
  await loginAsRoot(page)

  const options = await apiRequest<SystemOption[]>(page, '/api/option/')
  const announcementsOption = options.data?.find(
    (option) => option.key === 'console_setting.announcements'
  )
  const enabledOption = options.data?.find(
    (option) => option.key === 'console_setting.announcements_enabled'
  )
  if (!announcementsOption || !enabledOption) {
    throw new Error('Announcement options are missing')
  }
  const originalOptions = [announcementsOption, enabledOption]
  // A fresh installation stores an empty string, not necessarily "[]".
  const originalAnnouncements: Record<string, unknown>[] = JSON.parse(
    announcementsOption.value || '[]'
  )
  expect(Array.isArray(originalAnnouncements)).toBe(true)
  expect(originalAnnouncements.length).toBeLessThan(100)

  const id = Date.now()
  expect(originalAnnouncements.some((item) => item.id === id)).toBe(false)
  const announcement = {
    id,
    content: `E2E announcement ${id}`,
    extra: `E2E announcement details ${id}`,
    publishDate: new Date(id).toISOString(),
    type: 'default',
  }
  const unreadStats = { reads: 0, likes: 0, liked_by_me: false }
  const readStats = { reads: 1, likes: 0, liked_by_me: false }
  const likedStats = { reads: 1, likes: 1, liked_by_me: true }
  let published = false

  try {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: {
        options: [
          {
            key: announcementsOption.key,
            value: JSON.stringify([...originalAnnouncements, announcement]),
          },
          { key: enabledOption.key, value: true },
        ],
      },
    })
    published = true

    await page.goto('/dashboard/overview')
    await page.reload()
    const openDetails = page.getByRole('button', {
      name: new RegExp(`^${announcement.content}`),
    })
    // The button's direct parent owns this row's sibling interaction controls.
    const row = openDetails.locator('..')
    const rowReads = row.getByRole('img', { name: 'Reads: 1', exact: true })
    const rowLike = row.getByRole('button', {
      name: 'Like announcement',
      exact: true,
    })
    const rowUnlike = row.getByRole('button', {
      name: 'Unlike announcement',
      exact: true,
    })
    const dialog = page.getByRole('dialog', {
      name: 'Announcement Details',
      exact: true,
    })
    const dialogReads = dialog.getByRole('img', {
      name: 'Reads: 1',
      exact: true,
    })
    const dialogLike = dialog.getByRole('button', {
      name: 'Like announcement',
      exact: true,
    })
    const dialogUnlike = dialog.getByRole('button', {
      name: 'Unlike announcement',
      exact: true,
    })

    await expect(openDetails).toBeVisible()
    await expect(dialog).not.toBeVisible()
    await expect(
      row.getByRole('img', { name: 'Reads: 0', exact: true })
    ).toBeVisible()
    await expect(rowLike).toHaveText('0')
    await expect(rowLike).toHaveAttribute('title', 'Likes: 0')
    await expect(rowLike).toHaveAttribute('aria-pressed', 'false')
    await expect(rowLike).toBeEnabled()
    const initial = await apiRequest<AnnouncementStatsMap>(
      page,
      '/api/announcements/stats'
    )
    expect(initial.data?.[id]).toEqual(unreadStats)

    await openDetails.click()
    await expect(dialog).toBeVisible()
    await expect(
      dialog.getByText(announcement.content, { exact: true })
    ).toBeVisible()
    await expect(
      dialog.getByText(announcement.extra, { exact: true })
    ).toBeVisible()
    await expect(dialogReads).toBeVisible()
    await expect(dialogLike).toHaveText('0')
    await expect(dialogLike).toBeEnabled()
    await dialogLike.click()
    await expect(dialogUnlike).toHaveAttribute('aria-pressed', 'true')
    await expect(dialogUnlike).toHaveText('1')
    await expect(dialogUnlike).toHaveAttribute('title', 'Likes: 1')
    await expect(dialogUnlike).toBeEnabled()
    await expect.poll(async () => {
      const stats = await apiRequest<AnnouncementStatsMap>(
        page,
        '/api/announcements/stats'
      )
      return stats.data?.[id]
    }).toEqual(likedStats)

    await dialog.getByRole('button', { name: 'Close', exact: true }).click()
    await expect(dialog).not.toBeVisible()
    await expect(rowReads).toBeVisible()
    await expect(rowUnlike).toHaveText('1')
    await expect(rowUnlike).toHaveAttribute('title', 'Likes: 1')
    await expect(rowUnlike).toHaveAttribute('aria-pressed', 'true')
    await expect(rowUnlike).toBeEnabled()

    await page.reload()
    await expect(rowReads).toBeVisible()
    await expect(rowUnlike).toHaveText('1')
    await expect(rowUnlike).toHaveAttribute('title', 'Likes: 1')
    await expect(rowUnlike).toHaveAttribute('aria-pressed', 'true')
    await expect(rowUnlike).toBeEnabled()

    // Await the repeated read itself, rather than accepting a cached count of 1.
    const [repeatedRead] = await Promise.all([
      page.waitForResponse(
        (response) =>
          response.request().method() === 'POST' &&
          response.url() ===
            new URL(`/api/announcements/${id}/read`, page.url()).href
      ),
      openDetails.click(),
    ])
    expect(repeatedRead.ok()).toBe(true)
    expect(await repeatedRead.json()).toMatchObject({
      success: true,
      data: likedStats,
    })
    await expect(dialog).toBeVisible()
    await expect(dialogReads).toBeVisible()
    await expect(dialogUnlike).toBeEnabled()
    await dialogUnlike.click()
    await expect(dialogLike).toHaveAttribute('aria-pressed', 'false')
    await expect(dialogLike).toHaveText('0')
    await expect(dialogLike).toHaveAttribute('title', 'Likes: 0')
    await expect(dialogLike).toBeEnabled()
    await expect(dialogReads).toBeVisible()
    await expect.poll(async () => {
      const stats = await apiRequest<AnnouncementStatsMap>(
        page,
        '/api/announcements/stats'
      )
      return stats.data?.[id]
    }).toEqual(readStats)

    await dialog.getByRole('button', { name: 'Close', exact: true }).click()
    await expect(dialog).not.toBeVisible()
    await page.reload()
    await expect(rowReads).toBeVisible()
    await expect(rowLike).toHaveText('0')
    await expect(rowLike).toHaveAttribute('title', 'Likes: 0')
    await expect(rowLike).toHaveAttribute('aria-pressed', 'false')
    await expect(rowLike).toBeEnabled()
    const persisted = await apiRequest<AnnouncementStatsMap>(
      page,
      '/api/announcements/stats'
    )
    expect(persisted.data?.[id]).toEqual(readStats)
  } finally {
    try {
      if (published) {
        await apiRequest(page, `/api/announcements/${id}/like`, {
          method: 'DELETE',
        })
        const cleared = await apiRequest<AnnouncementStatsMap>(
          page,
          '/api/announcements/stats'
        )
        expect(cleared.data?.[id]).toMatchObject({
          likes: 0,
          liked_by_me: false,
        })
      }
    } finally {
      // Unpublishing hides retained reads; isolated CI database teardown removes them.
      await apiRequest(page, '/api/option/batch', {
        method: 'PUT',
        data: { options: originalOptions },
      })
      const restored = await apiRequest<SystemOption[]>(page, '/api/option/')
      for (const original of originalOptions) {
        expect(
          restored.data?.find((option) => option.key === original.key)
        ).toEqual(original)
      }
    }
  }
})
