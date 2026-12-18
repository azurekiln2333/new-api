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
/**
 * Original request content: the capture states a log carries, and the shape of
 * the payload the detail endpoint returns. Nothing here stores the prompt in a
 * list record; the text is fetched only while an authorized detail is open.
 */
import type {
  LogOtherData,
  RequestContentMetadata,
  RequestPluginAdminStep,
} from '../types'

/**
 * What request processing concluded about a request, as administrators see it:
 * - `blocked`: a rule or a review policy stopped the request.
 * - `suspect`: a keyword hit was let through, or the review judged the request
 *   violating or uncertain and it was let through.
 * - `review_failed`: the review could not return a usable decision.
 * - `allowed`: the review returned an allowed verdict.
 * - `processed`: a request plugin changed or found request content.
 * Nothing is derived from a regular user's log payload: `hit_action`,
 * `judgment`, `released` and `review` exist under `admin_info` only.
 */
export type LogAuditState =
  | 'blocked'
  | 'suspect'
  | 'review_failed'
  | 'allowed'
  | 'reviewed'
  | 'processed'

export interface LogAuditSummary {
  state: LogAuditState
  /** Independent rule evidence (keyword findings) let through. */
  observedHits: number
  /** Steps whose review did not return a usable verdict. */
  reviewFailed: boolean
  /** Steps whose review flagged the request and were let through. */
  reviewHits: number
}

/**
 * Counts the request processing steps whose rule let a matched request
 * through, which the relay records as `hit_action: "observe"`. The field is
 * written under `admin_info` only, so a regular user's log payload never
 * carries one.
 */
export function countObservedHits(steps: RequestPluginAdminStep[]): number {
  return steps.filter(isObservedRuleHit).length
}

export type ReviewVerdictState =
  | 'violates'
  | 'allowed'
  | 'suspected'
  | 'unknown'

/** Normalize display aliases without changing any stored verdict. */
export function getReviewVerdictState(
  verdict: string | undefined
): ReviewVerdictState {
  const normalized = (verdict ?? '').trim().toLowerCase()
  if (['violates', 'violation', 'violated'].includes(normalized)) {
    return 'violates'
  }
  if (['allowed', 'allow', 'pass', 'passed', 'safe'].includes(normalized)) {
    return 'allowed'
  }
  if (['uncertain', 'review', 'suspected'].includes(normalized)) {
    return 'suspected'
  }
  return 'unknown'
}

/**
 * The review judgment of one stored step, judged the way the server's log
 * audit filter judges it: the stored `judgment` first, then the review record.
 *
 * - `rejected`: the review judged the request violating.
 * - `uncertain`: the review returned an uncertain verdict.
 * - `unknown`: the review returned an enum this build does not know; the raw
 *   value is kept for display.
 * - `allowed`: the review allowed the request.
 * - `failed`: the review could not return a usable verdict (`review_failed`,
 *   `invalid_verdict`, a recorded failure, or a review record without a usable
 *   verdict).
 */
export type ReviewVerdict =
  | 'rejected'
  | 'uncertain'
  | 'unknown'
  | 'allowed'
  | 'failed'

/**
 * The review judgment of a step, or null when the step holds no review. Only
 * the review's own fields are read: what was done with the request is
 * `getAuditOutcomes`.
 */
export function getReviewVerdict(
  step: Pick<RequestPluginAdminStep, 'judgment' | 'review'>
): ReviewVerdict | null {
  switch (step.judgment) {
    case 'confirmed':
      return 'rejected'
    case 'review_passed':
      return 'allowed'
    case 'review_failed':
    case 'invalid_verdict':
      return 'failed'
  }
  if (!step.review) return null
  if (step.review.failure) return 'failed'
  switch (getReviewVerdictState(step.review.verdict)) {
    case 'violates':
      return 'rejected'
    case 'allowed':
      return 'allowed'
    case 'suspected':
      return 'uncertain'
    case 'unknown':
      return step.review.verdict?.trim() ? 'unknown' : 'failed'
  }
}

/** Whether a review verdict is one the review itself flagged as suspect. */
export function isFlaggedReviewVerdict(verdict: ReviewVerdict | null) {
  return verdict === 'rejected' || verdict === 'uncertain'
}

/** Whether a step holds a review record: only those form the audit summary. */
export function isAuditStep(step: RequestPluginAdminStep): boolean {
  return step.plugin === 'request-filter' && Boolean(step.review)
}

function hasHitAction(step: RequestPluginAdminStep) {
  return step.hit_action === 'reject' || step.hit_action === 'observe'
}

/** Whether a request-filter step carries a keyword-list finding. */
export function hasKeywordFinding(step: RequestPluginAdminStep): boolean {
  if (step.rule === 'keywords' || step.rule_id === 'keywords') return true
  return (step.findings ?? []).some((finding) => finding.rule === 'keywords')
}

export interface AuditStepOutcomes {
  /** A keyword or rule hit stopped the request. */
  blocked: boolean
  /** The review's policy stopped the request. */
  blockedByReview: boolean
  /** Independent rule evidence (a keyword hit) was let through. */
  observed: boolean
  /** The review let the request through after a violating, uncertain or failed verdict. */
  releasedByReview: boolean
  /** The review judgment, or null when the step holds no review. */
  verdict: ReviewVerdict | null
}

/**
 * The audit outcomes of one stored step, mirroring the server's log audit
 * filter: only request-filter steps count, the keyword outcome and the review
 * verdict are judged independently, and a reply check's stop or a legacy
 * request-filter reject without `hit_action` (or any request-filter stop
 * without a hit action) is a keyword block. What was done to the request is
 * read from the recorded `released` flag first, then from the action. A step
 * without a review never counts as a review hit: its observe action is a
 * plain rule hit let through.
 */
export function getAuditOutcomes(
  step: RequestPluginAdminStep
): AuditStepOutcomes {
  const verdict = getReviewVerdict(step)
  let blocked = false
  let keywordHit = false
  if (step.plugin === 'request-filter') {
    if (step.stage === 'reply') {
      blocked = step.action === 'stop'
    } else if (step.action !== 'fail') {
      const hit =
        !hasHitAction(step) && step.action === 'reject'
          ? 'reject'
          : step.hit_action
      if (hit === 'reject') blocked = true
      else if (hit === 'observe') {
        // A review step records `observe` to mean it released the request;
        // only an actual keyword finding is independent rule evidence.
        keywordHit = step.action !== 'reject' && hasKeywordFinding(step)
      } else if (hasKeywordFinding(step)) {
        if (step.action === 'reject') blocked = true
        else keywordHit = true
      }
    }
  }
  // What was done to the request is read from the recorded execution facts:
  // `released` when the relay wrote it, otherwise the action. A review can
  // only stop or release its own step; whether it flagged the request is the
  // verdict, never a block by itself.
  const released =
    step.released ?? (step.action !== 'reject' && step.action !== 'stop')
  const blockedByReview = !blocked && !released && verdict !== null
  // A review released the request after it flagged it or could not decide; a
  // passed review is `allowed`, and an unknown verdict is shown as recorded.
  const releasedByReview = verdict !== null && released && verdict !== 'allowed'
  // Observed counts independent rule evidence let through; a review's own
  // release is `releasedByReview`, not a rule hit. A keyword hit stopped by
  // the review's own reject action is not a keyword block either.
  const observed = keywordHit && !blocked && !(verdict !== null && !released)
  return {
    blocked,
    blockedByReview,
    observed,
    releasedByReview,
    verdict,
  }
}

/** Whether a step stopped the request: a keyword block or a stopped review. */
export function isAuditBlocked(step: RequestPluginAdminStep): boolean {
  const { blocked, blockedByReview } = getAuditOutcomes(step)
  return blocked || blockedByReview
}

/** Whether a step is a keyword hit that was let through without a review. */
export function isObservedRuleHit(step: RequestPluginAdminStep): boolean {
  return getAuditOutcomes(step).observed
}

/**
 * The review step an administrator reads first: a blocked one, otherwise a
 * violating verdict, uncertain, failed, unknown, allowed, then any review.
 * Only request-filter steps with a review record are considered.
 */
export function findAuditReviewStep(
  steps: RequestPluginAdminStep[]
): RequestPluginAdminStep | undefined {
  const reviews = steps.filter(isAuditStep)
  const withVerdict = (test: (verdict: ReviewVerdict | null) => boolean) =>
    reviews.find((step) => test(getReviewVerdict(step)))
  return (
    reviews.find(isAuditBlocked) ??
    withVerdict((verdict) => verdict === 'rejected') ??
    withVerdict((verdict) => verdict === 'uncertain') ??
    withVerdict((verdict) => verdict === 'failed') ??
    withVerdict((verdict) => verdict === 'unknown') ??
    withVerdict((verdict) => verdict === 'allowed') ??
    reviews.at(-1)
  )
}

/**
 * The single status an administrator's log list and details state for a
 * request:
 *
 * - `blocked`: a rule or a review policy stopped the request.
 * - `suspect`: a keyword hit was let through, or the review judged it
 *   violating or uncertain and it was let through.
 * - `review_failed`: the review could not return a usable verdict and the
 *   request went through.
 * - `allowed`: the review returned an allowed verdict.
 * - `processed`: a request plugin changed the request or found content.
 *
 * A keyword hit let through keeps `suspect` beside an allowed or failed
 * review; the review verdict is shown separately. The audit summary covers
 * request-filter steps with a review record; the raw steps of every plugin
 * stay listed in the details. Nothing is derived from a regular user's log
 * payload: `hit_action`, `judgment`, `released` and `review` exist under
 * `admin_info` only.
 */
export function summarizeLogAudit(
  adminInfo: LogOtherData['admin_info'] | undefined
): LogAuditSummary | null {
  const steps = adminInfo?.request_plugins ?? []
  // Every request-filter step counts: a keyword block or an observe hit is
  // stored without a review record, and it still states what happened.
  const auditSteps = steps.filter((step) => step.plugin === 'request-filter')
  if (auditSteps.length === 0) return null
  const outcomes = auditSteps.map(getAuditOutcomes)
  const observedHits = outcomes.filter((item) => item.observed).length
  const reviewHits = outcomes.filter(
    (item) =>
      item.releasedByReview &&
      (isFlaggedReviewVerdict(item.verdict) || item.verdict === 'unknown')
  ).length
  const reviewFailed = outcomes.some(
    (item) =>
      item.verdict === 'failed' &&
      (item.releasedByReview || item.blockedByReview)
  )
  const counts = { observedHits, reviewHits, reviewFailed }
  // A processed badge is stated only for a log whose plugin steps carry no
  // audit evidence at all; another plugin's rejection is not an audit hit.
  const processed = steps.some(
    (step) =>
      (step.effects ?? 0) > 0 ||
      (step.plugin !== 'request-filter' && Boolean(step.findings?.length))
  )
  const auditOnly = outcomes.every(
    (item) =>
      item.verdict === null &&
      !item.blocked &&
      !item.blockedByReview &&
      !item.observed &&
      !item.releasedByReview
  )
  if (auditOnly) return processed ? { ...counts, state: 'processed' } : null
  if (outcomes.some((item) => item.blocked || item.blockedByReview)) {
    return { ...counts, state: 'blocked' }
  }
  if (observedHits > 0 || reviewHits > 0) return { ...counts, state: 'suspect' }
  if (reviewFailed) return { ...counts, state: 'review_failed' }
  if (auditSteps.some((step) => getReviewVerdict(step) === 'allowed')) {
    return { ...counts, state: 'allowed' }
  }
  if (processed) return { ...counts, state: 'processed' }
  return null
}

/**
 * One label per capture state. The status describes what was stored, never
 * whether the request succeeded, so a failed request can still be `recorded`.
 */
export const REQUEST_CONTENT_STATUS_LABELS: Record<string, string> = {
  not_recorded: 'Not recorded',
  recorded: 'Captured',
  truncated: 'Captured (truncated)',
  no_content: 'No prompt content in this request',
  unsupported: 'Content type not captured',
  invalid: 'Request body could not be parsed',
  unavailable: 'Request body was not read',
  disabled: 'Prompt capture is disabled',
  storage_failed: 'Prompt content could not be stored',
}

/** The two states for which the detail endpoint actually holds a payload. */
const RETRIEVABLE_STATUSES: ReadonlySet<string> = new Set([
  'recorded',
  'truncated',
])

export function getRequestContentStatusLabel(status?: string): string {
  if (status && Object.hasOwn(REQUEST_CONTENT_STATUS_LABELS, status)) {
    return REQUEST_CONTENT_STATUS_LABELS[status]
  }
  return REQUEST_CONTENT_STATUS_LABELS.unavailable
}

/**
 * A reference without a retrievable status never reaches the server: a cleared
 * ref (storage failure) or a body that was never captured cannot be fetched.
 * Legacy logs carry no metadata at all.
 */
export function canLoadRequestContent(
  metadata: RequestContentMetadata | undefined
): metadata is RequestContentMetadata & { ref: string } {
  return (
    !!metadata?.ref &&
    (!metadata.status ||
      RETRIEVABLE_STATUSES.has(metadata.status) ||
      metadata.status === 'invalid')
  )
}

/** Field name -> label for the prompt fields the server captures per protocol. */
export const REQUEST_CONTENT_FIELD_LABELS: Record<string, string> = {
  messages: 'Messages',
  prompt: 'Prompt',
  input: 'Input',
  instructions: 'Instructions',
  system: 'System',
  contents: 'Contents',
  systemInstruction: 'System instruction',
  system_instruction: 'System instruction',
}

export type RequestContentField = {
  name: string
  label: string
  value: unknown
}

/** Keep the server's field order stable and ignore unknown extras. */
export function getRequestContentFields(
  payload: unknown
): RequestContentField[] {
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
    return []
  }
  const record = payload as Record<string, unknown>
  return Object.entries(REQUEST_CONTENT_FIELD_LABELS)
    .filter(([name]) => Object.hasOwn(record, name))
    .map(([name, label]) => ({ name, label, value: record[name] }))
}

export type RequestContentMessage = {
  index: number
  role: string
  /** Flattened text; empty when the message carries only non-text parts. */
  text: string
  /** The parts this message holds, in order, when they are not plain text. */
  structure: unknown
}

/**
 * Flatten one OpenAI-style message. Text parts are joined in their original
 * order; any other part (an image, a tool call) is kept as structure so the
 * renderer can show a code block instead of silently dropping it.
 */
function toRequestContentMessage(value: unknown, index: number) {
  if (!value || typeof value !== 'object' || Array.isArray(value)) {
    return null
  }
  const message = value as Record<string, unknown>
  const role = typeof message.role === 'string' ? message.role : ''
  const content = message.content ?? message.parts
  if (typeof content === 'string') {
    return { index, role, text: content, structure: null }
  }
  if (!Array.isArray(content)) {
    // A message without content (for example a tool call) is shown whole.
    return { index, role, text: '', structure: message }
  }
  const texts: string[] = []
  let hasOtherParts = false
  for (const part of content) {
    if (
      part &&
      typeof part === 'object' &&
      !Array.isArray(part) &&
      typeof (part as Record<string, unknown>).text === 'string'
    ) {
      texts.push((part as Record<string, unknown>).text as string)
    } else {
      hasOtherParts = true
    }
  }
  return {
    index,
    role,
    text: texts.join('\n'),
    structure: hasOtherParts ? content : null,
  }
}

export function getRequestContentMessages(
  value: unknown
): RequestContentMessage[] {
  if (!Array.isArray(value)) return []
  const messages: RequestContentMessage[] = []
  for (let index = 0; index < value.length; index++) {
    const message = toRequestContentMessage(value[index], index)
    if (message) messages.push(message)
  }
  return messages
}
