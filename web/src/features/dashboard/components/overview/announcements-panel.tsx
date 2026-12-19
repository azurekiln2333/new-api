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
import { Megaphone } from 'lucide-react'
import { memo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { AnnouncementInteractions } from '@/components/announcement-interactions'
import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import { ScrollArea } from '@/components/ui/scroll-area'
import { useAnnouncements } from '@/features/dashboard/hooks/use-status-data'
import { getPreviewText } from '@/features/dashboard/lib'
import type { AnnouncementItem } from '@/features/dashboard/types'
import { getAnnouncementColorClass } from '@/lib/colors'
import { formatDateTimeObject } from '@/lib/time'
import { cn } from '@/lib/utils'

import { PanelWrapper } from '../ui/panel-wrapper'
import { AnnouncementDetailModal } from './announcement-detail-dialog'

const AnnouncementStatusDot = memo(function AnnouncementStatusDot(props: {
  type?: string
}) {
  return (
    <span
      className={cn(
        'mt-1.5 inline-block size-2 shrink-0 rounded-full',
        getAnnouncementColorClass(props.type)
      )}
    />
  )
})

export function AnnouncementsPanel() {
  const { t } = useTranslation()
  const { items: list, loading } = useAnnouncements()
  const [selectedAnnouncement, setSelectedAnnouncement] =
    useState<AnnouncementItem | null>(null)
  const [isDialogOpen, setIsDialogOpen] = useState(false)

  const handleAnnouncementClick = (item: AnnouncementItem) => {
    setSelectedAnnouncement(item)
    setIsDialogOpen(true)
  }

  return (
    <PanelWrapper
      title={
        <span className='flex items-center gap-2'>
          <IconBadge tone='warning' size='sm'>
            <Megaphone />
          </IconBadge>
          {t('Announcements')}
        </span>
      }
      description={t('Latest platform updates and notices')}
      loading={loading}
      empty={!list.length}
      emptyMessage={t('No announcements at this time')}
      height='h-72'
      contentClassName='p-0 sm:p-0'
    >
      <ScrollArea className='h-72'>
        <div>
          {list.map((item: AnnouncementItem, idx: number) => {
            const key = item.id ?? `announcement-${idx}`
            return (
              <div
                key={key}
                className={cn(
                  'group hover:bg-muted/40 px-3.5 py-2.5 transition-colors sm:px-4 sm:py-3',
                  idx < list.length - 1 && 'border-border/60 border-b'
                )}
              >
                <Button
                  type='button'
                  variant='ghost'
                  onClick={() => handleAnnouncementClick(item)}
                  aria-haspopup='dialog'
                  className='h-auto w-full justify-start rounded-none p-0 text-left whitespace-normal hover:bg-transparent dark:hover:bg-transparent'
                >
                  <div className='flex w-full items-start gap-2.5'>
                    <AnnouncementStatusDot type={item.type} />
                    <div className='flex min-w-0 flex-1 flex-col gap-1'>
                      <p className='line-clamp-1 text-sm font-medium'>
                        {getPreviewText(item.content)}
                      </p>
                      <div className='flex flex-wrap items-center justify-between gap-2'>
                        {item.publishDate && (
                          <time className='text-muted-foreground/60 text-xs'>
                            {formatDateTimeObject(new Date(item.publishDate))}
                          </time>
                        )}
                        <span className='text-muted-foreground/40 text-xs opacity-0 transition-opacity group-focus-within:opacity-100 group-hover:opacity-100'>
                          {t('Click for details')}
                        </span>
                      </div>
                    </div>
                  </div>
                </Button>
                <div className='pl-4.5'>
                  <AnnouncementInteractions id={item.id} />
                </div>
              </div>
            )
          })}
        </div>
      </ScrollArea>

      <AnnouncementDetailModal
        open={isDialogOpen}
        onOpenChange={setIsDialogOpen}
        announcement={selectedAnnouncement}
      />
    </PanelWrapper>
  )
}
