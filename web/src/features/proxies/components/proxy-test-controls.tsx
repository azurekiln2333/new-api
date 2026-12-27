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
import { Gauge } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'

import type { ProxyTests } from '../hooks/use-proxy-tests'

/** Tests many proxies; the button itself counts them while it runs. */
export function TestAllButton(props: {
  tests: ProxyTests
  ids: number[]
  label: string
}) {
  const { t } = useTranslation()
  const progress = props.tests.progress
  return (
    <Button
      size='sm'
      variant='outline'
      disabled={progress !== null || props.ids.length === 0}
      onClick={() => void props.tests.testAll(props.ids)}
    >
      {progress ? (
        <Spinner aria-hidden='true' />
      ) : (
        <Gauge className='size-4' aria-hidden='true' />
      )}
      {progress
        ? t('Testing {{done}} of {{total}}', { ...progress })
        : props.label}
    </Button>
  )
}

/** Outcome of the last "test all" under the toolbar that started it. */
export function TestSummary(props: {
  tests: ProxyTests
  onShowFailures: () => void
}) {
  const { t } = useTranslation()
  const summary = props.tests.summary
  if (!summary) return null
  return (
    <p
      role='status'
      className='text-muted-foreground flex flex-wrap items-center gap-x-2 text-xs'
    >
      {t('Test all finished: {{passed}} passed, {{failed}} failed', {
        ...summary,
      })}
      {summary.failed > 0 && (
        <Button
          size='sm'
          variant='link'
          className='h-auto p-0 text-xs'
          onClick={props.onShowFailures}
        >
          {t('Show failures')}
        </Button>
      )}
    </p>
  )
}
