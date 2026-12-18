/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { ThumbsUpIcon, ViewIcon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useQuery } from '@tanstack/react-query'
import { useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { LoadingState } from '@/components/loading-state'
import { RichContent } from '@/components/rich-content'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Separator } from '@/components/ui/separator'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import { hashNotice } from './notice-stats'
import { useNoticeStats } from './use-notice-stats'

export interface NoticePanelProps {
  notice: string
  /** True only while the Notice tab/page is visible. */
  active: boolean
  loading?: boolean
  /** Refresh the host's public Notice query before retrying its statistics. */
  refetchNotice?: () => Promise<string>
}

/** Content plus a pinned interaction bar; the host retains its Close action. */
export function NoticePanel(props: NoticePanelProps) {
  const { t } = useTranslation()
  const notice = props.notice.trim()
  const hash = useQuery({
    queryKey: ['notice', 'revision', notice],
    queryFn: () => hashNotice(notice),
    enabled: props.active && !props.loading && !!notice,
    staleTime: Infinity,
    retry: false,
    meta: { errorToast: false },
  })
  if (!props.active) return null
  if (props.loading) {
    return <LoadingState message={t('Loading...')} className='min-h-48' />
  }
  if (!notice) {
    return (
      <EmptyState
        title={t('No announcements at this time')}
        className='min-h-48'
      />
    )
  }
  return (
    <NoticeRevision
      key={notice}
      notice={notice}
      noticeHash={hash.data ?? ''}
      hashing={hash.isPending}
      hashFailed={hash.isError}
      refetchNotice={props.refetchNotice}
      retryHash={() => {
        void hash.refetch()
      }}
    />
  )
}

type NoticeRevisionProps = {
  notice: string
  noticeHash: string
  hashing: boolean
  hashFailed: boolean
  refetchNotice?: () => Promise<string>
  retryHash: () => void
}

function NoticeRevision(props: NoticeRevisionProps) {
  const { t, i18n } = useTranslation()
  const refetchNotice = props.refetchNotice
  const activity = useNoticeStats(
    props.noticeHash,
    !!props.noticeHash,
    refetchNotice
      ? async () => (await refetchNotice()).trim() === props.notice
      : undefined
  )
  const root = useRef<HTMLDivElement>(null)
  const sentinel = useRef<HTMLDivElement>(null)
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { markRead, viewerKey, stats } = activity
  const statsReady = stats !== undefined
  const readByMe = stats?.read_by_me === true

  useEffect(() => {
    const rootNode = root.current
    const sentinelNode = sentinel.current
    const viewport = rootNode?.querySelector<HTMLElement>(
      '[data-slot="scroll-area-viewport"]'
    )
    if (
      !viewport ||
      !sentinelNode ||
      !viewerKey ||
      !statsReady ||
      readByMe ||
      activity.readPending ||
      activity.readFailed
    ) {
      return
    }
    const checkBottom = () => {
      if (document.visibilityState === 'hidden' || viewport.clientHeight <= 0) {
        return
      }
      // Markdown images have no layout height until they finish loading. Do
      // not count a temporarily short document as fully read.
      if (
        [...viewport.querySelectorAll('img')].some((image) => !image.complete)
      ) {
        return
      }
      if (
        viewport.scrollTop + viewport.clientHeight >=
        viewport.scrollHeight - 16
      ) {
        markRead()
      }
    }
    viewport.addEventListener('scroll', checkBottom, { passive: true })
    viewport.addEventListener('load', checkBottom, true)
    viewport.addEventListener('error', checkBottom, true)
    document.addEventListener('visibilitychange', checkBottom)
    const resize = new ResizeObserver(checkBottom)
    resize.observe(viewport)
    resize.observe(sentinelNode)
    const observer =
      typeof IntersectionObserver === 'undefined'
        ? null
        : new IntersectionObserver(
            (entries) => {
              if (entries.some((entry) => entry.isIntersecting)) checkBottom()
            },
            { root: viewport, threshold: 1 }
          )
    observer?.observe(sentinelNode)
    checkBottom()
    return () => {
      viewport.removeEventListener('scroll', checkBottom)
      viewport.removeEventListener('load', checkBottom, true)
      viewport.removeEventListener('error', checkBottom, true)
      document.removeEventListener('visibilitychange', checkBottom)
      resize.disconnect()
      observer?.disconnect()
    }
  }, [
    activity.readFailed,
    activity.readPending,
    markRead,
    readByMe,
    statsReady,
    viewerKey,
  ])

  useEffect(() => {
    const viewport = root.current?.querySelector<HTMLElement>(
      '[data-slot="scroll-area-viewport"]'
    )
    if (!viewport) return
    // The shared ScrollArea exposes only root props. Name and focus its actual
    // viewport here without changing other ScrollArea consumers.
    viewport.tabIndex = 0
    viewport.setAttribute('role', 'region')
    viewport.setAttribute('aria-label', t('Notice content'))
  }, [t])

  const reads = stats ? formatNumber(stats.reads, locale) : ''
  const likes = stats ? formatNumber(stats.likes, locale) : ''

  return (
    <div className='flex min-w-0 flex-col gap-3'>
      <div ref={root}>
        <ScrollArea className='h-[min(52vh,28rem)] pr-3'>
          <div className='min-w-0 [overflow-wrap:anywhere]'>
            <RichContent breaks content={props.notice} />
            <div ref={sentinel} aria-hidden='true' className='h-px' />
          </div>
        </ScrollArea>
      </div>
      <Separator />
      <div
        role='group'
        aria-label={t('Notice activity')}
        aria-busy={activity.pending || props.hashing || activity.loading}
        className='text-muted-foreground flex shrink-0 flex-wrap items-center gap-3 text-xs'
      >
        {(props.hashing || (!props.hashFailed && activity.loading)) && (
          <span role='status'>
            <LoadingState inline size='sm' message={t('Loading...')} />
          </span>
        )}
        {(props.hashFailed || activity.failed) && (
          <>
            <span role='status'>{t('Notice activity is unavailable')}</span>
            <Button
              type='button'
              variant='ghost'
              size='xs'
              disabled={activity.retrying}
              onClick={props.hashFailed ? props.retryHash : activity.retry}
            >
              {t('Retry')}
            </Button>
          </>
        )}
        {stats && !props.hashFailed && (
          <>
            <span
              role='img'
              aria-label={t('Reads: {{value}}', {
                value: reads,
              })}
              className='inline-flex items-center gap-1 tabular-nums'
            >
              <HugeiconsIcon
                icon={ViewIcon}
                aria-hidden='true'
                className='size-3.5'
              />
              {reads}
            </span>
            {viewerKey ? (
              <Button
                type='button'
                variant='ghost'
                size='sm'
                className={cn(
                  'min-h-8 tabular-nums',
                  stats.liked_by_me && 'text-primary'
                )}
                aria-label={
                  stats.liked_by_me ? t('Unlike notice') : t('Like notice')
                }
                title={t('Likes: {{value}}', { value: likes })}
                aria-pressed={stats.liked_by_me}
                aria-busy={activity.likePending}
                disabled={activity.likePending}
                onClick={activity.toggleLike}
              >
                <HugeiconsIcon
                  icon={ThumbsUpIcon}
                  aria-hidden='true'
                  data-icon='inline-start'
                />
                {likes}
              </Button>
            ) : (
              <span
                role='img'
                aria-label={t('Likes: {{value}}', { value: likes })}
                className='inline-flex items-center gap-1 tabular-nums'
              >
                <HugeiconsIcon
                  icon={ThumbsUpIcon}
                  aria-hidden='true'
                  className='size-3.5'
                />
                {likes}
              </span>
            )}
            {viewerKey && stats.read_by_me && (
              <Badge variant='secondary'>{t('Notice read')}</Badge>
            )}
            {viewerKey && activity.readFailed && (
              <Button
                type='button'
                variant='ghost'
                size='xs'
                disabled={activity.readPending}
                onClick={activity.retryRead}
              >
                {t('Retry marking as read')}
              </Button>
            )}
          </>
        )}
      </div>
    </div>
  )
}
