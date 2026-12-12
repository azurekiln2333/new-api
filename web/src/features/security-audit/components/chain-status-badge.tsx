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
import { Loader2, ShieldAlert, ShieldCheck, ShieldX } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import { resolveChainStatus, type ChainState } from '../lib/chain'
import { chainReasonLabel } from '../lib/labels'
import type { AuditChainStatus } from '../types'

const STATE_VARIANTS: Record<
  ChainState,
  'success' | 'warning' | 'danger' | 'neutral'
> = {
  verified: 'success',
  partial: 'warning',
  broken: 'danger',
  unverified: 'danger',
  unsupported: 'neutral',
}

const STATE_KEYS: Record<ChainState, string> = {
  verified: 'Verified',
  partial: 'Partially verified',
  broken: 'Broken',
  unverified: 'Not verified',
  unsupported: 'Not supported',
}

/**
 * One badge for the whole chain report. `supported` alone never renders as
 * verified, and a capped or broken scan keeps its own state and reason.
 */
export function ChainStatusBadge(props: {
  chain?: AuditChainStatus | null
  loading?: boolean
}) {
  const { t } = useTranslation()
  if (props.loading) {
    return <Loader2 className='text-muted-foreground size-4 animate-spin' />
  }
  const resolved = resolveChainStatus(props.chain)
  const reason = chainReasonLabel(resolved.reason, t)
  let detail = ''
  if (resolved.state === 'broken') {
    detail =
      resolved.firstBrokenSeq && resolved.missingToSeq
        ? t('First broken sequence {{first}}, missing up to {{missing}}', {
            first: resolved.firstBrokenSeq,
            missing: resolved.missingToSeq,
          })
        : resolved.missingToSeq
          ? t('The chain is missing rows up to sequence {{missing}}', {
              missing: resolved.missingToSeq,
            })
          : resolved.firstBrokenSeq
            ? t('The first broken sequence is {{first}}', {
                first: resolved.firstBrokenSeq,
              })
            : ''
  }
  const Icon =
    resolved.state === 'verified'
      ? ShieldCheck
      : resolved.state === 'unsupported'
        ? ShieldAlert
        : ShieldX
  return (
    <span className='inline-flex min-w-0 items-center gap-1.5'>
      <Tooltip>
        <TooltipTrigger
          render={
            <StatusBadge
              icon={Icon}
              label={t(STATE_KEYS[resolved.state])}
              variant={STATE_VARIANTS[resolved.state]}
              copyable={false}
              tabIndex={reason || detail ? 0 : undefined}
            />
          }
        />
        {(reason || detail) && (
          <TooltipContent>
            <div className='space-y-1'>
              {reason && <p>{reason}</p>}
              {detail && <p>{detail}</p>}
            </div>
          </TooltipContent>
        )}
      </Tooltip>
    </span>
  )
}
