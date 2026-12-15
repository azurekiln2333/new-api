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
*/
import { usageLogSchema, type UsageLog } from '@/features/usage-logs/data/schema'
import { parseLogOther } from '@/features/usage-logs/lib/format'
import type { RequestPluginAdminStep } from '@/features/usage-logs/types'

import type { InterceptionEntry } from '../types'

/** Project an audit-owned log snapshot into the common usage-log viewer. */
export function toInterceptionUsageLog(
  item: InterceptionEntry,
  fallbackId = item.id ?? 0
): UsageLog {
  const snapshot = item.log
  const log = usageLogSchema.parse({
    ...(snapshot ?? {}),
    id: snapshot?.id ?? fallbackId,
    user_id: snapshot?.user_id ?? item.user_id ?? 0,
    created_at: snapshot?.created_at ?? item.created_at,
    type: snapshot?.type ?? (item.not_forwarded || item.outcome === 'blocked' ? 5 : 2),
    content: snapshot?.content ?? '',
    username: snapshot?.username ?? item.username ?? '',
    token_name: snapshot?.token_name ?? item.token_name ?? '',
    model_name: snapshot?.model_name ?? item.model_name ?? '',
    channel: snapshot?.channel ?? item.channel ?? 0,
    channel_name: snapshot?.channel_name ?? item.channel_name ?? '',
    token_id: snapshot?.token_id ?? item.token_id ?? 0,
    group: snapshot?.group ?? item.group ?? '',
    ip: snapshot?.ip ?? item.ip ?? '',
    request_id: snapshot?.request_id ?? item.request_id,
    other: snapshot?.other ?? '',
  })

  const other = parseLogOther(log.other) ?? {}
  const adminInfo = other.admin_info ?? {}
  const steps = [...(adminInfo.request_plugins ?? [])]
  const stepIndex = steps.findIndex(
    (step) =>
      step.instance === item.instance &&
      step.plugin === item.plugin &&
      step.stage === item.stage
  )
  const existing = stepIndex >= 0 ? steps[stepIndex] : undefined
  const review = item.review ?? buildReviewResult(item)
  const step: RequestPluginAdminStep = {
    ...existing,
    instance: item.instance,
    name: item.name ?? existing?.name,
    plugin: item.plugin,
    stage: item.stage,
    action: item.action ?? existing?.action,
    duration_ms: item.duration_ms ?? existing?.duration_ms,
    judgment: item.judgment ?? existing?.judgment,
    released: item.released ?? existing?.released,
    review_failure: item.review_failure ?? existing?.review_failure,
    review_truncated: item.review_truncated ?? existing?.review_truncated,
    review: review
      ? {
          ...existing?.review,
          ...review,
          model: review.model ?? existing?.review?.model ?? item.review_model ?? '',
        }
      : existing?.review,
  }
  if (stepIndex >= 0) steps[stepIndex] = step
  else steps.push(step)

  return {
    ...log,
    other: JSON.stringify({
      ...other,
      admin_info: { ...adminInfo, request_plugins: steps },
    }),
  }
}

function buildReviewResult(item: InterceptionEntry) {
  const review = {
    model: item.review_model ?? '',
    verdict: item.review_verdict,
    category: item.review_category,
    raw_output: item.review_raw_output,
    text: item.review_text,
    truncated: item.review_truncated,
    duration_ms: item.review_duration_ms,
    prompt_tokens: item.review_prompt_tokens,
    completion_tokens: item.review_completion_tokens,
    quota: item.review_quota,
    failure: item.review_failure,
    policy: item.review_policy,
    reused: item.review_reused,
  }
  return Object.values(review).some((value) => value !== undefined) ? review : undefined
}
