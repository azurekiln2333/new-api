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
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge, type StatusBadgeProps } from '@/components/status-badge'
import { Badge } from '@/components/ui/badge'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { PluginIcon } from '@/features/task-plugins/components/plugin-icon'
import {
  REQUEST_PLUGIN_EFFORT_LABELS,
  REQUEST_PLUGIN_STAGE_LABELS,
} from '@/features/task-plugins/lib/request-plugins'
import { toIntlLocale } from '@/i18n/languages'
import { formatBytes, formatNumber } from '@/lib/format'
import { resolveLocalizedText } from '@/lib/localized-text'
import { cn } from '@/lib/utils'

import {
  findAuditReviewStep,
  getAuditOutcomes,
  getReviewVerdict,
  getReviewVerdictState,
  summarizeLogAudit,
  type LogAuditSummary,
} from '../lib/request-content'
import type {
  LogOtherData,
  RequestPluginAdminStep,
  RequestPluginRecordAttachment,
  RequestPluginRecordChange,
  RequestPluginRecordEntry,
  RequestPluginRecordItem,
} from '../types'
import { DetailRow } from './dialogs/log-detail-layout'

const CHANGE_OP_LABELS: Record<string, string> = {
  replace: 'Rewrite',
  add: 'Add',
  remove: 'Delete',
  move: 'Move',
  copy: 'Copy',
  test: 'Check',
}

const VALUE_TYPE_LABELS: Record<string, string> = {
  string: 'Text',
  number: 'Number',
  boolean: 'Boolean',
  array: 'List',
  object: 'Object',
  null: 'Empty',
}

const VALUE_LENGTH_LABELS: Record<string, string> = {
  string: 'Text, {{value}} characters',
  array: 'List, {{value}} items',
  object: 'Object, {{value}} fields',
}

const FINDING_CATEGORY_LABELS: Record<string, string> = {
  email: 'Email address',
  phone: 'Phone number',
  id_card: 'ID card number',
  bank_card: 'Bank card number',
  api_key: 'API key',
  ipv4: 'IP address',
  custom: 'Custom rule',
}

const IMAGE_FORMAT_NAMES: Record<string, string> = {
  'image/png': 'PNG',
  'image/jpeg': 'JPEG',
  'image/webp': 'WebP',
  'image/gif': 'GIF',
  'image/avif': 'AVIF',
  'image/heic': 'HEIC',
  'image/bmp': 'BMP',
  'image/svg+xml': 'SVG',
}

const ATTACHMENT_KIND_LABELS: Record<string, string> = {
  image: 'Image',
  document: 'Document',
  audio: 'Audio',
  video: 'Video',
  other: 'File',
}

const ATTACHMENT_UNCHECKED_REASONS: Record<string, string> = {
  unsupported: 'No text can be read from this kind of file',
  reference: 'The file is not in the request',
  too_large: 'The file is too large',
  unreadable: 'The file could not be opened',
  limit: 'This request reached its checking limit',
  no_text: 'No text in the file',
  busy: 'Server busy',
  not_rewritable: 'Cannot be rewritten',
}

function imageFormatName(mime: string) {
  return IMAGE_FORMAT_NAMES[mime] ?? mime.replace(/^image\//, '').toUpperCase()
}

type RecordedFinding = { rule?: string; category?: string; count: number }

/**
 * Splits recorded findings into matched request-filter keyword summaries
 * and every other finding. The relay stores multiple matched words in one
 * category string, so preserve that exact evidence instead of parsing commas
 * that may be part of a configured word. Any other rule may carry a category
 * name that differs from its ID, so those stay findings.
 */
function splitFindings(plugin: string, findings: RecordedFinding[]) {
  const namesMatchedWords = (finding: RecordedFinding) =>
    Boolean(
      plugin === 'request-filter' &&
      finding.rule === 'keywords' &&
      finding.category
    )
  const matchedWords = findings
    .filter(namesMatchedWords)
    .map((finding) => (finding.category as string).trim())
    .filter(Boolean)
  return {
    matchedWords: [...new Set(matchedWords)],
    findings: findings.filter(
      (finding) => finding.category && !namesMatchedWords(finding)
    ),
  }
}

/**
 * One line of finding counts: known categories are translated, any other kept
 * as recorded.
 */
function formatFindings(
  findings: RecordedFinding[],
  locale: string | undefined,
  t: (key: string) => string
) {
  return findings
    .map((finding) => {
      const label = FINDING_CATEGORY_LABELS[finding.category as string]
      const category = label ? t(label) : (finding.category as string)
      return `${category} × ${formatNumber(finding.count, locale)}`
    })
    .join(', ')
}

type RequestPluginRecordProps = {
  items: RequestPluginRecordItem[]
  /** Plugin icons are served to super admins only; others see the name avatar. */
  loadIcons?: boolean
  /** Private request-filter findings are rendered only for administrators. */
  isAdmin?: boolean
}

/**
 * What request processing did to a request, in the words the log owner sees:
 * each plugin, the stage it ran at, and what it changed, found or refused.
 */
export function RequestPluginRecord(props: RequestPluginRecordProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  // The record is written once and never reordered, so its position is a
  // stable identity.
  const items = props.items.map((item, position) => ({
    item,
    id: String(position),
  }))
  return (
    <div className='space-y-2'>
      {items.map(({ item, id }) =>
        'plugin' in item ? (
          <RecordEntry
            key={id}
            entry={item}
            loadIcons={props.loadIcons}
            isAdmin={props.isAdmin}
          />
        ) : (
          <p key={id} className='text-muted-foreground text-xs'>
            {t('{{value}} more steps are not shown', {
              value: formatNumber(item.truncated, locale),
            })}
          </p>
        )
      )}
    </div>
  )
}

function RecordEntry(props: {
  entry: RequestPluginRecordEntry
  loadIcons?: boolean
  isAdmin?: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const entry = props.entry
  const name = resolveLocalizedText(entry.name, i18n.language) || entry.plugin
  const notice = resolveLocalizedText(entry.notice, i18n.language)
  const changes = (entry.changes ?? []).map((change, position) => ({
    change,
    id: String(position),
  }))
  const attachments = (entry.attachments ?? []).map((attachment, position) => ({
    attachment,
    id: String(position),
  }))
  const headersSet = entry.headers?.set ?? []
  const headersRemoved = entry.headers?.remove ?? []
  const headersOverridden = new Set(
    (entry.headers?.overridden ?? []).map((name) => name.toLowerCase())
  )
  // Private request-filter evidence (matched words, matched rules, other
  // findings) is rendered only for administrators; another plugin's findings
  // are part of the record every log owner sees.
  const recordedFindings =
    !props.isAdmin && entry.plugin === 'request-filter'
      ? []
      : (entry.findings ?? [])
  const { matchedWords, findings: recordedCounts } = splitFindings(
    entry.plugin,
    recordedFindings
  )
  const matchedRules = [
    ...new Set(
      recordedFindings
        .map((item) => item.rule)
        .filter((rule): rule is string => Boolean(rule))
    ),
  ]
  const findings = formatFindings(recordedCounts, locale, t)

  return (
    <div className='bg-background/60 min-w-0 space-y-1.5 rounded border p-2'>
      <div className='flex min-w-0 flex-wrap items-center gap-1.5'>
        <PluginIcon
          plugin={{ key: entry.plugin, name, hasIcon: props.loadIcons }}
          size={16}
        />
        <span className='min-w-0 text-xs font-medium break-words'>{name}</span>
        <StatusBadge
          variant='neutral'
          label={t(
            REQUEST_PLUGIN_STAGE_LABELS[entry.stage] ?? entry.stage ?? ''
          )}
          size='sm'
          copyable={false}
        />
        {entry.unchecked && (
          <StatusBadge
            variant='neutral'
            label={entry.audio ? t('Audio not checked') : t('Not checked')}
            size='sm'
            copyable={false}
          />
        )}
        {entry.rejected && (
          <StatusBadge
            variant='danger'
            label={
              entry.stage === 'reply'
                ? t('Stopped (code: {{code}})', { code: entry.rejected.code })
                : t('Blocked (code: {{code}})', { code: entry.rejected.code })
            }
            size='sm'
            copyable={false}
          />
        )}
      </div>
      {notice && <p className='text-xs break-words'>{notice}</p>}
      {changes.map(({ change, id }) => (
        <ChangeLine key={id} change={change} locale={locale} />
      ))}
      {(entry.more_changes ?? 0) > 0 && (
        <p className='text-muted-foreground text-xs'>
          {t('{{value}} more changes', {
            value: formatNumber(entry.more_changes, locale),
          })}
        </p>
      )}
      {headersSet.length > 0 && (
        <DetailRow
          label={t('Headers set')}
          value={
            <HeaderNames names={headersSet} overridden={headersOverridden} />
          }
          mono
        />
      )}
      {headersRemoved.length > 0 && (
        <DetailRow
          label={t('Headers removed')}
          value={
            <HeaderNames
              names={headersRemoved}
              overridden={headersOverridden}
            />
          }
          mono
        />
      )}
      {entry.reasoning_effort && (
        <DetailRow
          label={t('Reasoning Effort')}
          value={t(
            REQUEST_PLUGIN_EFFORT_LABELS[entry.reasoning_effort] ??
              entry.reasoning_effort
          )}
        />
      )}
      {entry.media?.map((media) => {
        const values = {
          index: media.index + 1,
          from: `${imageFormatName(media.from.mime)} ${formatBytes(media.from.bytes, locale)}`,
          to: `${imageFormatName(media.to.mime)} ${formatBytes(media.to.bytes, locale)}`,
        }
        return (
          <p key={media.index} className='text-xs'>
            {media.lossless
              ? t('Image {{index}}: {{from}} → {{to}} (lossless)', values)
              : t('Image {{index}}: {{from}} → {{to}}', values)}
          </p>
        )
      })}
      {attachments.length > 0 && (
        // The list holds every attachment or only the ones the plugin
        // read, sent or rewrote, so its items are not numbered.
        <DetailRow
          label={t('Attachments')}
          value={
            <>
              {attachments.map(({ attachment, id }) => (
                <AttachmentLine key={id} attachment={attachment} />
              ))}
              {(entry.more_attachments ?? 0) > 0 && (
                <span className='text-muted-foreground block'>
                  {t('{{value}} more attachments', {
                    value: formatNumber(entry.more_attachments, locale),
                  })}
                </span>
              )}
            </>
          }
        />
      )}
      {(entry.masked ?? 0) > 0 && (
        <DetailRow
          label={t('Masked parts')}
          value={formatNumber(entry.masked, locale)}
        />
      )}
      {matchedWords.length > 0 && (
        <DetailRow label={t('Matched')} value={matchedWords.join(', ')} />
      )}
      {matchedRules.length > 0 && (
        <DetailRow label={t('Rules')} value={matchedRules.join(', ')} mono />
      )}
      {findings && <DetailRow label={t('Findings')} value={findings} />}
    </div>
  )
}

/** One attachment: what kind of file it was, and how much of it was checked. */
function AttachmentLine(props: { attachment: RequestPluginRecordAttachment }) {
  const { t } = useTranslation()
  const attachment = props.attachment
  const kind = ATTACHMENT_KIND_LABELS[attachment.kind] ?? 'File'
  const reason = attachment.reason
    ? ATTACHMENT_UNCHECKED_REASONS[attachment.reason]
    : undefined
  let status: ReactNode = attachment.status
  if (attachment.status === 'checked') {
    status = <span className='text-muted-foreground'>{t('Checked')}</span>
  } else if (attachment.status === 'truncated') {
    // Colored words at the size of the line, not pills.
    status = (
      <StatusBadge
        type='text'
        variant='warning'
        label={t('Only the first part was checked')}
        className='text-xs'
        copyable={false}
      />
    )
  } else if (attachment.status === 'unchecked') {
    status = (
      <>
        <span className='font-medium'>{t('Not checked')}</span>
        {reason && <span className='text-muted-foreground'>{t(reason)}</span>}
      </>
    )
  }
  return (
    <span className='flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 break-normal'>
      <span>{t(kind)}</span>
      {status}
      {attachment.rewritten && (
        <StatusBadge
          type='text'
          variant='info'
          label={t('Content rewritten')}
          className='text-xs'
          copyable={false}
        />
      )}
    </span>
  )
}

/** Header names, with the ones the channel replaced afterwards muted. */
function HeaderNames(props: { names: string[]; overridden: Set<string> }) {
  const { t } = useTranslation()
  const kept = props.names.filter(
    (name) => !props.overridden.has(name.toLowerCase())
  )
  const replaced = props.names.filter((name) =>
    props.overridden.has(name.toLowerCase())
  )
  return (
    <>
      {kept.length > 0 && <span className='block'>{kept.join(', ')}</span>}
      {replaced.length > 0 && (
        <span className='text-muted-foreground block'>
          <span>{replaced.join(', ')}</span>
          <span className='block font-sans'>
            {t('Replaced by the channel setting')}
          </span>
        </span>
      )}
    </>
  )
}

function ChangeLine(props: {
  change: RequestPluginRecordChange
  locale?: string
}) {
  const { t } = useTranslation()
  const change = props.change
  const overridden = change.overridden === true
  const opLabel = CHANGE_OP_LABELS[change.op]
  const target = change.from ? `${change.from} → ${change.path}` : change.path
  let detail = null
  if (change.value !== undefined) {
    detail = (
      <span
        className={cn(
          'min-w-0 font-mono text-[11px] break-all',
          overridden && 'text-muted-foreground'
        )}
      >
        {JSON.stringify(change.value)}
      </span>
    )
  } else if (change.type) {
    const lengthLabel = VALUE_LENGTH_LABELS[change.type]
    const typeLabel = VALUE_TYPE_LABELS[change.type]
    let text = typeLabel ? t(typeLabel) : change.type
    if (lengthLabel && change.length !== undefined) {
      text = t(lengthLabel, {
        value: formatNumber(change.length, props.locale),
      })
    }
    detail = <span className='text-muted-foreground text-xs'>{text}</span>
  }
  return (
    <div className='flex min-w-0 flex-col gap-1 sm:flex-row sm:items-start sm:gap-2'>
      <StatusBadge
        variant='neutral'
        label={opLabel ? t(opLabel) : change.op}
        size='sm'
        className='shrink-0 font-medium'
        copyable={false}
      />
      <span
        className={cn(
          'min-w-0 font-mono text-[11px] leading-relaxed break-all',
          overridden && 'text-muted-foreground'
        )}
      >
        {target}
      </span>
      {detail}
      {overridden && (
        <span className='text-muted-foreground text-xs'>
          {t('Replaced by the channel setting')}
        </span>
      )}
    </div>
  )
}

/**
 * One label per known review verdict, and the raw value as the fallback so an
 * enum this build does not know is still shown instead of a blank line.
 */
function reviewVerdictLabel(
  verdict: string | undefined,
  t: (key: string) => string
) {
  switch (getReviewVerdictState(verdict)) {
    case 'violates':
      return t('Violates')
    case 'allowed':
      return t('Allowed')
    case 'suspected':
      return t('Suspected')
    default:
      return verdict?.trim() ?? ''
  }
}

function reviewCategoryLabel(category: string, t: (key: string) => string) {
  const labels: Record<string, string> = {
    malware: 'Malware',
    exploitation: 'Exploitation',
    intrusion: 'Intrusion',
    credential_theft: 'Credential theft',
    ddos: 'Denial of service',
    jailbreak: 'Jailbreak',
    other_cyber_abuse: 'Other cyber abuse',
  }
  return labels[category] ? t(labels[category]) : category
}

/** What a review's policy does with a verdict: stop or let through. */
function reviewPolicyLabel(
  policy: string | undefined,
  t: (key: string) => string
) {
  switch (policy) {
    case 'reject':
      return t('Reject')
    case 'allow':
      return t('Allow')
    default:
      return policy ?? ''
  }
}

/** Whether a stored step was let through: the recorded release, else the action. */
function isReleasedStep(step: RequestPluginAdminStep) {
  return step.released ?? (step.action !== 'reject' && step.action !== 'stop')
}

/**
 * What was done with a step, in the words the log owner reads: the recorded
 * execution first, never the verdict. `Blocked` is a stopped request,
 * `Released` a review that ran and let the request through, `Let through` a
 * rule hit that was observed without a review.
 */
function handlingLabel(
  step: RequestPluginAdminStep,
  t: (key: string) => string
): string {
  const { blocked, blockedByReview, releasedByReview, verdict } =
    getAuditOutcomes(step)
  if (blocked || blockedByReview) return t('Blocked')
  if (releasedByReview) return t('Released')
  if (verdict === 'allowed') return t('Allowed')
  const released = isReleasedStep(step)
  if (verdict === null) {
    return released ? t('Let through') : t('Blocked')
  }
  return released ? t('Released') : t('Blocked')
}

/**
 * The review model's verdict for one stored step, as administrators read it
 * in the log list: a violation is danger, an allowed verdict success, a
 * failure or an uncertain verdict warning, and an enum this build does not
 * know keeps its raw value. A failed review is `AI: Review failed`; what was
 * done with the request is a separate badge.
 */
function reviewOutcome(
  review: NonNullable<RequestPluginAdminStep['review']>,
  judgment?: string
): {
  label: string
  variant: StatusBadgeProps['variant']
  rawVerdict?: string
} | null {
  const verdict = getReviewVerdict({ review, judgment })
  if (verdict === 'failed') {
    return { label: 'AI: Review failed', variant: 'warning' }
  }
  if (verdict === 'rejected') {
    return { label: 'AI: Violates', variant: 'danger' }
  }
  if (verdict === 'allowed') return { label: 'AI: Allowed', variant: 'success' }
  if (verdict === 'uncertain') {
    return { label: 'AI: Suspected', variant: 'warning' }
  }
  if (!review.verdict?.trim()) return null
  return {
    label: 'AI: {{verdict}}',
    variant: 'neutral',
    rawVerdict: review.verdict,
  }
}

/**
 * Every request processing run, with what administrators need to trace it.
 */
export function RequestPluginAdminSteps(props: {
  steps: RequestPluginAdminStep[]
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const steps = props.steps.map((step, position) => ({
    step,
    id: String(position),
  }))
  const showsHandling = (step: RequestPluginAdminStep) =>
    step.plugin === 'request-filter' && Boolean(step.review || step.judgment)
  return (
    <div className='space-y-2'>
      {steps.map(({ step, id }) => {
        const recordedFindings = step.findings ?? []
        const { matchedWords, findings: recordedCounts } = splitFindings(
          step.plugin,
          recordedFindings
        )
        const rules = [
          ...new Set(
            [step.rule, ...recordedFindings.map((item) => item.rule)].filter(
              Boolean
            )
          ),
        ]
        const findings = formatFindings(recordedCounts, locale, t)
        const error = step.error_class || step.error
        const rawVerdict = step.review?.verdict
        const policy = reviewPolicyLabel(step.review?.policy, t)
        // The audit words belong to request-filter steps; another plugin's
        // review record is listed raw.
        const audit =
          step.plugin === 'request-filter' ? getAuditOutcomes(step) : null
        const handled =
          audit && showsHandling(step) ? handlingLabel(step, t) : null
        // The stored step keeps its own verdict: a failure is a separate
        // "Review failure" row, and only the audit summary words the review
        // as failed, allowed or suspect. A step outside the audit summary (a
        // non request-filter plugin) lists the recorded verdict verbatim.
        let verdict = t('No verdict')
        if (rawVerdict?.trim()) {
          if (!audit) {
            verdict = rawVerdict
          } else {
            switch (getReviewVerdictState(rawVerdict)) {
              case 'violates':
                verdict = t('AI: Violates')
                break
              case 'allowed':
                verdict = t('AI: Allowed')
                break
              case 'suspected':
                verdict = t('AI: Suspected')
                break
              default:
                verdict = t('AI: {{verdict}}', {
                  verdict: reviewVerdictLabel(rawVerdict, t) || rawVerdict,
                })
            }
          }
        } else if (step.review?.failure) {
          verdict = t('Review failed')
        }
        return (
          <div
            key={id}
            className='bg-background/60 min-w-0 space-y-1 rounded border p-2'
          >
            <DetailRow
              label={t('Instance')}
              value={
                step.name ? `${step.name} (${step.instance})` : step.instance
              }
            />
            <DetailRow label={t('Plugin')} value={step.plugin} mono />
            {step.version && (
              <DetailRow label={t('Version')} value={step.version} mono />
            )}
            <DetailRow
              label={t('Stage')}
              value={t(
                REQUEST_PLUGIN_STAGE_LABELS[step.stage] ?? step.stage ?? ''
              )}
            />
            {step.duration_ms !== undefined && (
              <DetailRow
                label={t('Duration')}
                value={t('{{value}} ms', {
                  value: formatNumber(step.duration_ms, locale),
                })}
              />
            )}
            {error && <DetailRow label={t('Error')} value={error} mono />}
            {step.judgment && (
              <DetailRow
                label={t('Review judgment')}
                value={step.judgment}
                mono
              />
            )}
            {handled && <DetailRow label={t('Handled')} value={handled} />}
            {step.review && (
              <>
                <DetailRow
                  label={t('Review model')}
                  value={step.review.model}
                  mono
                />
                <DetailRow label={t('Review verdict')} value={verdict} mono />
                {step.review.category && step.review.category !== 'none' && (
                  <DetailRow
                    label={t('Review category')}
                    value={reviewCategoryLabel(step.review.category, t)}
                    mono
                  />
                )}
                {policy && (
                  <DetailRow label={t('Review policy')} value={policy} />
                )}
                {step.review.failure && (
                  <DetailRow
                    label={t('Review failure')}
                    value={step.review.failure}
                    mono
                  />
                )}
                {step.review.truncated && (
                  <DetailRow
                    label={t('Review note')}
                    value={t('Truncated review input')}
                  />
                )}
                {step.review.reused && (
                  <DetailRow
                    label={t('Review note')}
                    value={t('Reused review result')}
                  />
                )}
              </>
            )}
            {rules.length > 0 && (
              <DetailRow label={t('Rules')} value={rules.join(', ')} mono />
            )}
            {matchedWords.length > 0 && (
              <DetailRow label={t('Matched')} value={matchedWords.join(', ')} />
            )}
            {findings && <DetailRow label={t('Findings')} value={findings} />}
          </div>
        )
      })}
    </div>
  )
}

/**
 * The status an administrator's log list and details state for a request:
 * `Blocked` when a rule or a review policy stopped it, `Review failed` when
 * the review could not decide and the request went through, `Suspect hit`
 * when a rule or the review model flagged it and it was let through,
 * `Processed` when request processing ran without a review. The review
 * verdict is a separate badge beside the status. Nothing is shown for a
 * regular user.
 */
export function RequestPluginLogMarker(props: {
  items?: RequestPluginRecordItem[]
  adminInfo?: LogOtherData['admin_info']
}) {
  const { t, i18n } = useTranslation()
  const adminInfo = props.adminInfo
  const items = props.items ?? []
  const summary: LogAuditSummary | null = summarizeLogAudit(adminInfo)
  // Reading or checking alone did nothing to the request, and neither did a
  // plugin that could not read it. A request-filter finding is private rule
  // evidence: it is counted only in the administrator projection.
  const names = new Set(
    items
      .filter(
        (item): item is RequestPluginRecordEntry =>
          'plugin' in item &&
          Boolean(
            item.changes?.length ||
            item.headers ||
            item.reasoning_effort ||
            item.media?.length ||
            item.masked ||
            (item.findings?.length &&
              (item.plugin !== 'request-filter' || adminInfo !== undefined)) ||
            item.notice ||
            item.rejected ||
            item.attachments?.some((attachment) => attachment.rewritten)
          )
      )
      .map(
        (entry) =>
          resolveLocalizedText(entry.name, i18n.language) || entry.plugin
      )
  )
  const adminSteps = adminInfo?.request_plugins ?? []
  const adminReviewStep = findAuditReviewStep(adminSteps)
  const adminReview = adminReviewStep?.review
  const reviewOutcomeBadge = adminReview
    ? reviewOutcome(adminReview, adminReviewStep?.judgment)
    : null
  let aiBadgeLabel = ''
  if (reviewOutcomeBadge) {
    aiBadgeLabel = reviewOutcomeBadge.rawVerdict
      ? t('AI: {{verdict}}', {
          verdict:
            reviewVerdictLabel(reviewOutcomeBadge.rawVerdict, t) ||
            reviewOutcomeBadge.rawVerdict,
        })
      : t(reviewOutcomeBadge.label)
  }
  const reviewVerdict = adminReviewStep
    ? (getAuditOutcomes(adminReviewStep).verdict ?? undefined)
    : undefined
  const reviewContext = adminReview
    ? t('Request review: {{plugin}} · {{model}} · {{verdict}}', {
        plugin: adminReviewStep?.name || adminReviewStep?.plugin || '',
        model: adminReview.model,
        verdict:
          reviewVerdict === 'failed'
            ? t('Review failed')
            : reviewVerdictLabel(adminReview.verdict, t) ||
              adminReview.verdict ||
              t('No verdict'),
      })
    : ''
  const nameOutcomeTooltip = `${t('Review failed')} · ${
    summary?.state === 'blocked' ? t('Blocked') : t('Released')
  }`
  const reviewHitTooltip =
    (summary?.reviewHits ?? 0) > 0
      ? t(
          'The site model review flagged this request and was configured to let it through.'
        )
      : t('Review failed')
  const suspiciousTooltip =
    (summary?.observedHits ?? 0) > 0
      ? t(
          'A request processing rule matched this request and was configured to let it through.'
        )
      : reviewHitTooltip
  const suspicious = summary?.state === 'suspect'
  // `Processed` states request processing ran without a review outcome: it is
  // the audit summary's own state, or the fallback for a log whose public
  // record names a plugin but whose administrator record carries no review.
  const processed =
    summary?.state === 'processed' ||
    (!summary && names.size > 0 && !reviewOutcomeBadge)
  let hitBadge: ReactNode = null
  if (summary?.state === 'blocked') {
    hitBadge = (
      <TooltipProvider delay={300}>
        <Tooltip>
          <TooltipTrigger render={<span className='w-fit' tabIndex={0} />}>
            <StatusBadge
              label={t('Blocked')}
              variant='danger'
              size='sm'
              copyable={false}
            />
          </TooltipTrigger>
          <TooltipContent side='top' className='max-w-xs break-words'>
            {t('A request processing rule blocked this request.')}
          </TooltipContent>
        </Tooltip>
      </TooltipProvider>
    )
  } else if (summary?.state === 'review_failed') {
    hitBadge = (
      <TooltipProvider delay={300}>
        <Tooltip>
          <TooltipTrigger render={<span className='w-fit' tabIndex={0} />}>
            <StatusBadge
              label={t('Review failed')}
              variant='warning'
              size='sm'
              copyable={false}
            />
          </TooltipTrigger>
          <TooltipContent side='top' className='max-w-xs break-words'>
            {nameOutcomeTooltip}
          </TooltipContent>
        </Tooltip>
      </TooltipProvider>
    )
  } else if (suspicious) {
    hitBadge = (
      <TooltipProvider delay={300}>
        <Tooltip>
          <TooltipTrigger render={<span className='w-fit' tabIndex={0} />}>
            <StatusBadge
              label={t('Suspect hit')}
              variant='warning'
              size='sm'
              copyable={false}
            />
          </TooltipTrigger>
          <TooltipContent side='top' className='max-w-xs break-words'>
            {suspiciousTooltip}
          </TooltipContent>
        </Tooltip>
      </TooltipProvider>
    )
  }
  let aiBadge: ReactNode = null
  if (reviewOutcomeBadge) {
    aiBadge = (
      <TooltipProvider delay={300}>
        <Tooltip>
          <TooltipTrigger render={<span className='w-fit' tabIndex={0} />}>
            <StatusBadge
              label={aiBadgeLabel}
              variant={reviewOutcomeBadge.variant}
              size='sm'
              copyable={false}
            />
          </TooltipTrigger>
          <TooltipContent side='top' className='max-w-xs break-words'>
            {reviewContext || t('In-site AI model review')}
          </TooltipContent>
        </Tooltip>
      </TooltipProvider>
    )
  }
  if (!hitBadge && !aiBadge && !processed) return null
  return (
    <span className='flex w-fit max-w-full min-w-0 flex-wrap items-center gap-1'>
      {hitBadge}
      {aiBadge}
      {processed ? (
        <TooltipProvider delay={300}>
          <Tooltip>
            <TooltipTrigger render={<span className='w-fit' tabIndex={0} />}>
              <StatusBadge
                label={t('Processed')}
                variant='info'
                size='sm'
                copyable={false}
              />
            </TooltipTrigger>
            <TooltipContent side='top' className='max-w-xs break-words'>
              {t('Request processing: {{names}}', {
                names:
                  [...names].join(', ') ||
                  [
                    ...new Set(
                      adminSteps.map((step) => step.name || step.plugin)
                    ),
                  ].join(', '),
              })}
            </TooltipContent>
          </Tooltip>
        </TooltipProvider>
      ) : null}
    </span>
  )
}

/**
 * What the log states about a request, in the words administrators read:
 * `Blocked` when a rule or a review policy stopped it, `Suspect hit` when a
 * keyword hit or the review model flagged it and it was let through,
 * `Review failed` when the review could not decide and the request went
 * through, `Allowed` for a passed review, `Processed` when request processing
 * ran without a review.
 */
function auditOutcome(
  summary: LogAuditSummary,
  t: (key: string) => string
): { label: string; variant: StatusBadgeProps['variant'] } {
  switch (summary.state) {
    case 'blocked':
      return { label: t('Blocked'), variant: 'danger' }
    case 'review_failed':
      return { label: t('Review failed'), variant: 'warning' }
    case 'allowed':
      return { label: t('Allowed'), variant: 'success' }
    case 'processed':
      return { label: t('Processed'), variant: 'info' }
    default:
      return { label: t('Suspect hit'), variant: 'warning' }
  }
}

/**
 * What request processing concluded about a request, who judged it and what
 * was done with it. Administrators only: the words, the model, the verdict
 * and the handling stay out of a regular user's view.
 */
export function LogAuditDetails(props: {
  adminInfo: LogOtherData['admin_info']
}) {
  const { t } = useTranslation()
  const adminInfo = props.adminInfo
  const summary = summarizeLogAudit(adminInfo)
  const steps = adminInfo?.request_plugins ?? []
  if (!summary || !adminInfo) return null
  const auditSteps = steps.filter((step) => step.plugin === 'request-filter')
  const reviewStep = findAuditReviewStep(steps)
  const matchedWords = [
    ...new Set(
      auditSteps.flatMap(
        (step) => splitFindings(step.plugin, step.findings ?? []).matchedWords
      )
    ),
  ]
  const hitRules = [
    ...new Set(
      auditSteps
        .flatMap((step) => [
          step.rule,
          step.rule_id,
          ...(step.findings ?? []).map((finding) => finding.rule),
        ])
        .filter((rule): rule is string => Boolean(rule))
    ),
  ]
  const review = reviewStep?.review
  const reviewVerdict = reviewStep ? getAuditOutcomes(reviewStep).verdict : null
  const verdict = reviewVerdictLabel(review?.verdict, t)
  const policy = reviewPolicyLabel(review?.policy, t)
  const outcome = auditOutcome(summary, t)
  const verdictBadge = review
    ? reviewOutcome(review, reviewStep?.judgment)
    : null
  let verdictValue: string | null = null
  let verdictVariant: StatusBadgeProps['variant'] = 'neutral'
  if (reviewVerdict === 'failed') {
    verdictValue = t('Review failed')
    verdictVariant = 'warning'
  } else if (verdict) {
    verdictValue = verdict
    verdictVariant = verdictBadge?.variant ?? 'neutral'
  }
  return (
    <div className='space-y-1'>
      <DetailRow
        label={t('Audit verdict')}
        value={
          <StatusBadge
            label={outcome.label}
            variant={outcome.variant}
            size='sm'
            copyable={false}
          />
        }
      />
      {matchedWords.length > 0 && (
        <DetailRow
          label={t('Matched words')}
          value={
            <span className='flex min-w-0 flex-wrap gap-1'>
              {matchedWords.map((word) => (
                <Badge
                  key={word}
                  variant='warning'
                  className='h-auto max-w-full overflow-visible text-left break-all whitespace-normal'
                >
                  {word}
                </Badge>
              ))}
            </span>
          }
        />
      )}
      {hitRules.length > 0 && (
        <DetailRow label={t('Matched rule')} value={hitRules.join(', ')} mono />
      )}
      {review && reviewStep && (
        <>
          <DetailRow label={t('Review model')} value={review.model} mono />
          {verdictValue && (
            <DetailRow
              label={t('Review verdict')}
              value={
                <StatusBadge
                  label={verdictValue}
                  variant={verdictVariant}
                  size='sm'
                  copyable={false}
                />
              }
            />
          )}
          <DetailRow
            label={t('Handling')}
            value={
              <StatusBadge
                label={handlingLabel(reviewStep, t)}
                variant={
                  getAuditOutcomes(reviewStep).blocked ||
                  getAuditOutcomes(reviewStep).blockedByReview
                    ? 'danger'
                    : 'warning'
                }
                size='sm'
                copyable={false}
              />
            }
          />
          {review.category && review.category !== 'none' && (
            <DetailRow
              label={t('Review category')}
              value={reviewCategoryLabel(review.category, t)}
              mono
            />
          )}
          {review.failure && (
            <DetailRow
              label={t('Review failure')}
              value={review.failure}
              mono
            />
          )}
          {review.truncated && (
            <DetailRow
              label={t('Review note')}
              value={t('Truncated review input')}
            />
          )}
          {review.reused && (
            <DetailRow
              label={t('Review note')}
              value={t('Reused review result')}
            />
          )}
          {policy && <DetailRow label={t('Review policy')} value={policy} />}
        </>
      )}
    </div>
  )
}
