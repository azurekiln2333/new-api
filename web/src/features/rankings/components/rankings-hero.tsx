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
import { useTranslation } from 'react-i18next'

import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectLabel,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import {
  getRankingPeriodLabel,
  isCanonicalRankingPeriod,
  normalizeRankingPeriod,
  RANKING_PERIOD_OPTIONS,
  type CanonicalRankingPeriod,
  type RankingPeriod,
} from '../types'

type RankingsHeroProps = {
  period: RankingPeriod
  onPeriodChange: (period: CanonicalRankingPeriod) => void
}

/**
 * Rankings title and the single shared period selector. The backend owns the
 * clock and window boundaries; this control only selects a canonical key.
 */
export function RankingsHero(props: RankingsHeroProps) {
  const { t } = useTranslation()
  const selectedPeriod = normalizeRankingPeriod(props.period)

  return (
    <section className='flex flex-col gap-5'>
      <div className='flex flex-col gap-2'>
        <h1 className='text-[clamp(1.75rem,4vw,2.5rem)] leading-[1.15] font-bold tracking-tight'>
          {t('Rankings')}
        </h1>
        <p className='text-muted-foreground/80 max-w-2xl text-sm'>
          {t(
            'Discover the most-used models and rising vendors on the platform, updated from live usage data.'
          )}
        </p>
      </div>

      <div className='flex max-w-full items-center gap-3'>
        <Label
          htmlFor='rankings-period'
          className='text-muted-foreground shrink-0 text-sm font-medium'
        >
          {t('Period')}
        </Label>
        <Select
          value={selectedPeriod}
          onValueChange={(value) => {
            if (isCanonicalRankingPeriod(value)) props.onPeriodChange(value)
          }}
        >
          <SelectTrigger
            id='rankings-period'
            aria-label={t('Period')}
            className='max-w-full min-w-0 flex-1 sm:w-52 sm:flex-none'
          >
            <SelectValue className='min-w-0 truncate'>
              {getRankingPeriodLabel(selectedPeriod, t)}
            </SelectValue>
          </SelectTrigger>
          <SelectContent alignItemWithTrigger={false}>
            {(['calendar', 'rolling', 'all'] as const).map((group) => (
              <SelectGroup key={group}>
                {group === 'calendar' && (
                  <SelectLabel>{t('Calendar periods')}</SelectLabel>
                )}
                {group === 'rolling' && (
                  <SelectLabel>{t('Rolling periods')}</SelectLabel>
                )}
                {RANKING_PERIOD_OPTIONS.filter(
                  (option) => option.group === group
                ).map((option) => (
                  <SelectItem key={option.id} value={option.id}>
                    {getRankingPeriodLabel(option.id, t)}
                  </SelectItem>
                ))}
              </SelectGroup>
            ))}
          </SelectContent>
        </Select>
      </div>
    </section>
  )
}
