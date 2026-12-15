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
import type { RequestPluginAdminStep, RequestReviewStatus } from '../types'

export type RequestReviewResult = {
  model: string
  status: RequestReviewStatus
}

/** Pull only the server-owned, administrator-scoped verdicts from log steps. */
export function getRequestReviewResults(
  steps: RequestPluginAdminStep[]
): RequestReviewResult[] {
  const results = new Map<string, RequestReviewResult>()
  for (const step of steps) {
    if (!step.review) continue
    let status: RequestReviewStatus | undefined
    if (step.review.failure) status = 'failed'
    else if (step.review.verdict === 'violates') status = 'flagged'
    else if (step.review.verdict === 'allowed') status = 'passed'
    if (!status) continue
    const result = { model: step.review.model, status }
    results.set(`${result.model}\u001f${status}`, result)
  }
  return [...results.values()]
}
