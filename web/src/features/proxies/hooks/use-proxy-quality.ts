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
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { checkProxyQuality, type ProxyQualityResult } from '../api'
import { runInSession, useProxySession } from './use-proxy-session'

export interface QualityCheck {
  running: boolean
  error: string
  result: ProxyQualityResult | null
}

export interface ProxyQuality {
  /** The last check of each proxy id since the page was opened. */
  checks: Readonly<Record<number, QualityCheck>>
  check: (id: number) => Promise<void>
}

/** Quality checks of proxies and node listeners. They run in the background,
 * so the details can be closed and opened again without losing the result. */
export function useProxyQuality(): ProxyQuality {
  const { t } = useTranslation()
  const client = useQueryClient()
  const session = useProxySession()
  const [checks, setChecks] = useState<ProxyQuality['checks']>({})

  const check = async (id: number) => {
    if (checks[id]?.running) return
    const save = (state: QualityCheck) =>
      setChecks((previous) => ({ ...previous, [id]: state }))
    save({ running: true, error: '', result: null })
    try {
      const result = await runInSession(session, undefined, (signal) =>
        checkProxyQuality(id, signal)
      )
      save({ running: false, error: '', result })
    } catch (failure) {
      if (!session.isCurrent()) return
      markServerErrorHandled(failure)
      save({
        running: false,
        error: getServerErrorMessage(failure, t('Failed to check proxy')),
        result: null,
      })
    }
    // The check also stores a connection result, which both lists show.
    for (const list of ['list', 'subscription-nodes']) {
      void client.invalidateQueries({ queryKey: [...session.queryKey, list] })
    }
  }

  return { checks, check }
}
