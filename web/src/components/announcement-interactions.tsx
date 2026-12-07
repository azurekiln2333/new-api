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
import { Eye, ThumbsUp } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { useAnnouncementStats } from '@/hooks/use-announcement-stats'
import { toIntlLocale } from '@/i18n/languages'
import { isAnnouncementId } from '@/lib/announcement-stats'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

/** Shared read count and independent like control, never a row-open trigger. */
export function AnnouncementInteractions(props: { id?: number | string }) {
  const { t, i18n } = useTranslation()
  const id = isAnnouncementId(props.id) ? props.id : undefined
  const interactions = useAnnouncementStats(id !== undefined)
  const stats = id === undefined ? undefined : interactions.stats?.[id]
  if (!stats || id === undefined) return null
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const reads = formatNumber(stats.reads, locale)
  const likes = formatNumber(stats.likes, locale)

  return (
    <div className='text-muted-foreground flex flex-wrap items-center gap-3 text-xs'>
      <span
        role='img'
        className='inline-flex items-center gap-1 tabular-nums'
        aria-label={t('Reads: {{value}}', { value: reads })}
        title={t('Reads: {{value}}', { value: reads })}
      >
        <Eye className='size-3.5' aria-hidden='true' />
        {reads}
      </span>
      <Button
        type='button'
        variant='ghost'
        size='xs'
        className={cn(
          'h-7 gap-1 px-1.5 tabular-nums',
          stats.liked_by_me && 'text-primary'
        )}
        aria-label={
          stats.liked_by_me
            ? t('Unlike announcement')
            : t('Like announcement')
        }
        title={t('Likes: {{value}}', { value: likes })}
        aria-pressed={stats.liked_by_me}
        disabled={interactions.pendingIds.includes(id)}
        onClick={() => interactions.toggleLike(id)}
      >
        <ThumbsUp
          className={cn('size-3.5', stats.liked_by_me && 'fill-current')}
          aria-hidden='true'
        />
        {likes}
      </Button>
    </div>
  )
}
