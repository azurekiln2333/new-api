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
import { ShieldCheck } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { TitledCard } from '@/components/ui/titled-card'
import type { UserProfile } from '@/features/profile/types'

type PrivacyCardProps = {
  profile: UserProfile
  onUpdate?: () => void
}

/**
 * IP recording is a site policy now. The card states that policy and offers no
 * control: a personal switch would either mislead the user or contradict the
 * server, which records the caller IP regardless of a user setting.
 */
export function PrivacyCard(_props: PrivacyCardProps) {
  const { t } = useTranslation()
  return (
    <TitledCard
      title={t('Record IP Address')}
      description={t('Log IP address for usage and error logs')}
      disableHoverEffect
    >
      <div className='flex min-w-0 items-start gap-2'>
        <ShieldCheck
          aria-hidden='true'
          className='text-muted-foreground mt-0.5 size-4 shrink-0'
        />
        <div className='min-w-0 space-y-1'>
          <p className='text-sm'>
            {t(
              'IP recording is a site policy set by an administrator. It cannot be changed here.'
            )}
          </p>
          <StatusBadge
            label={t('Managed by the administrator')}
            variant='neutral'
            copyable={false}
          />
        </div>
      </div>
    </TitledCard>
  )
}
