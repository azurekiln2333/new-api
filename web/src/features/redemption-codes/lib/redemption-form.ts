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
import type { TFunction } from 'i18next'
import { z } from 'zod'

import { parseQuotaFromDollars, quotaUnitsToEditableAmount } from '@/lib/format'

import {
  REDEMPTION_VALIDATION,
  getRedemptionFormErrorMessages,
} from '../constants'
import type { RedemptionFormData, Redemption } from '../types'

export function getRedemptionFormSchema(t: TFunction) {
  const msg = getRedemptionFormErrorMessages(t)
  return z
    .object({
      name: z
        .string()
        .min(REDEMPTION_VALIDATION.NAME_MIN_LENGTH, msg.NAME_LENGTH_INVALID)
        .max(REDEMPTION_VALIDATION.NAME_MAX_LENGTH, msg.NAME_LENGTH_INVALID),
      quota_dollars: z.number().min(0, t('Quota must be a positive number')),
      expired_time: z.date().nullable(),
      limit_per_user: z.boolean(),
      count: z
        .number()
        .int(t('Enter a positive integer'))
        .min(REDEMPTION_VALIDATION.COUNT_MIN, t('Enter a positive integer'))
        .max(Number.MAX_SAFE_INTEGER, t('Enter a positive integer'))
        .optional(),
      kind: z.enum(['quota', 'subscription']),
      subscription_plan_id: z.number().int().positive().optional(),
    })
    .superRefine((value, ctx) => {
      if (
        value.kind === 'quota' &&
        (value.count ?? 1) > REDEMPTION_VALIDATION.COUNT_MAX
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['count'],
          message: msg.COUNT_INVALID,
        })
      }
      if (value.kind === 'subscription' && !value.subscription_plan_id) {
        ctx.addIssue({
          code: 'custom',
          path: ['subscription_plan_id'],
          message: t('Select a subscription plan'),
        })
      }
    })
}

export type RedemptionFormValues = {
  name: string
  quota_dollars: number
  expired_time: Date | null
  limit_per_user: boolean
  count?: number
  kind: 'quota' | 'subscription'
  subscription_plan_id?: number
}

export const REDEMPTION_FORM_DEFAULT_VALUES: RedemptionFormValues = {
  name: '',
  quota_dollars: 10,
  expired_time: null,
  count: 1,
  limit_per_user: true,
  kind: 'quota',
  subscription_plan_id: undefined,
}

export function transformFormDataToPayload(
  data: RedemptionFormValues
): RedemptionFormData {
  return {
    name: data.name,
    quota:
      data.kind === 'subscription'
        ? 0
        : parseQuotaFromDollars(data.quota_dollars),
    expired_time: data.expired_time
      ? Math.floor(data.expired_time.getTime() / 1000)
      : 0,
    count: data.count || 1,
    limit_per_user: data.limit_per_user,
    kind: data.kind,
    subscription_plan_id:
      data.kind === 'subscription' ? data.subscription_plan_id : undefined,
  }
}

export function transformRedemptionToFormDefaults(
  redemption: Redemption
): RedemptionFormValues {
  return {
    name: redemption.name,
    quota_dollars: quotaUnitsToEditableAmount(redemption.quota),
    expired_time:
      redemption.expired_time > 0
        ? new Date(redemption.expired_time * 1000)
        : null,
    count: 1,
    limit_per_user: !!redemption.batch_id,
    kind: redemption.kind === 'subscription' ? 'subscription' : 'quota',
    subscription_plan_id: redemption.subscription_plan_id || undefined,
  }
}
