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
import type { RequestPluginAdminStep, ReviewJudgment } from '../types'

export type RequestReviewJudgment = ReviewJudgment

export type RequestReviewResult = {
  model: string
  judgment: RequestReviewJudgment
  /** Backward-compatible alias used by the R67 list badge. */
  status: RequestReviewJudgment
  released: boolean
  failure?: string
  truncated: boolean
}

/** Derive the administrator-only judgment from one server-owned plugin step. */
export function getRequestReviewResults(
  steps: RequestPluginAdminStep[]
): RequestReviewResult[] {
  const results = new Map<string, RequestReviewResult>()
  for (const step of steps) {
    const review = step.review
    const hasKeywordFinding = (step.findings ?? []).some(
      (finding) => finding.rule === 'keywords' || Boolean(finding.category)
    )
    if (!step.judgment && !review && !hasKeywordFinding) continue
    let judgment: RequestReviewJudgment = 'unreviewed'
    if (step.judgment === 'confirmed' || review?.verdict === 'violates') {
      judgment = 'confirmed'
    } else if (
      step.judgment === 'review_failed' ||
      (review?.failure && review.failure !== 'invalid_verdict')
    ) {
      judgment = 'review_failed'
    } else if (
      step.judgment === 'invalid_verdict' ||
      review?.failure === 'invalid_verdict'
    ) {
      judgment = 'invalid_verdict'
    } else if (step.judgment === 'review_passed' || review?.verdict === 'allowed') {
      judgment = 'review_passed'
    }
    const result = {
      model: review?.model ?? '',
      judgment,
      status: judgment,
      released: step.released === true || step.action === 'continue',
      failure: step.review_failure ?? review?.failure,
      truncated: step.review_truncated === true || review?.truncated === true,
    }
    results.set(`${result.model}\u001f${result.judgment}\u001f${result.released}`, result)
  }
  return [...results.values()]
}
