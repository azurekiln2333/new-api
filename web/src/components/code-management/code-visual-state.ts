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
import {
  DISABLED_ROW_DESKTOP,
  DISABLED_ROW_MOBILE,
} from '@/components/data-table'
import type { StatusVariant } from '@/components/status-badge'

export const CODE_STATUS = { ENABLED: 1, DISABLED: 2, USED: 3 } as const

export const CODE_STATUSES: Record<
  number,
  { labelKey: string; variant: StatusVariant; value: number }
> = {
  [CODE_STATUS.ENABLED]: { labelKey: 'Unused', variant: 'success', value: 1 },
  [CODE_STATUS.DISABLED]: {
    labelKey: 'Disabled',
    variant: 'neutral',
    value: 2,
  },
  [CODE_STATUS.USED]: { labelKey: 'Used', variant: 'neutral', value: 3 },
}

export type CodeVisualRecord = { status: number; expired_time: number }

/** The two existing APIs disagree only at the exact expiry second. */
export function isCodeExpired(
  expiredTime: number,
  status: number,
  expiresAtBoundary = false
): boolean {
  if (status !== CODE_STATUS.ENABLED || expiredTime === 0) return false
  const now = Date.now() / 1000
  return expiresAtBoundary ? expiredTime <= now : expiredTime < now
}

export function getCodeVisualState(
  code: CodeVisualRecord,
  expiresAtBoundary = false
) {
  const expired = isCodeExpired(
    code.expired_time,
    code.status,
    expiresAtBoundary
  )
  const configured = CODE_STATUSES[code.status]
  return {
    labelKey: expired ? 'Expired' : (configured?.labelKey ?? 'Unknown'),
    variant: expired
      ? ('warning' as const)
      : (configured?.variant ?? 'neutral'),
    inactive: code.status !== CODE_STATUS.ENABLED || expired,
  }
}

export function getCodeRowClassName(
  code: CodeVisualRecord,
  mobile: boolean,
  expiresAtBoundary = false
): string | undefined {
  if (!getCodeVisualState(code, expiresAtBoundary).inactive) return undefined
  return mobile ? DISABLED_ROW_MOBILE : DISABLED_ROW_DESKTOP
}
