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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

import { NoticeSection } from '../maintenance/notice-section'
import { AnnouncementsSection } from './announcements-section'

type AnnouncementsTab = 'notice' | 'announcements'

type AnnouncementsTabsProps = {
  notice: string
  announcementsEnabled: boolean
  announcementsData: string
}

export function AnnouncementsTabs({
  notice,
  announcementsEnabled,
  announcementsData,
}: AnnouncementsTabsProps) {
  const { t } = useTranslation()
  const [activeTab, setActiveTab] = useState<AnnouncementsTab>('notice')

  return (
    <Tabs
      value={activeTab}
      onValueChange={(value) => {
        if (value === 'notice' || value === 'announcements') {
          setActiveTab(value)
        }
      }}
      className='flex min-w-0 flex-col gap-4'
    >
      <TabsList
        aria-label={t('Announcements')}
        className='max-w-full flex-wrap'
      >
        <TabsTrigger value='notice'>{t('Site Pop-up Notice')}</TabsTrigger>
        <TabsTrigger value='announcements'>
          {t('Announcement List')}
        </TabsTrigger>
      </TabsList>
      <TabsContent value='notice' keepMounted className='min-w-0'>
        <NoticeSection
          defaultValue={notice}
          showTitle
          active={activeTab === 'notice'}
        />
      </TabsContent>
      <TabsContent value='announcements' keepMounted className='min-w-0'>
        <AnnouncementsSection
          enabled={announcementsEnabled}
          data={announcementsData}
          showTitle
        />
      </TabsContent>
    </Tabs>
  )
}
