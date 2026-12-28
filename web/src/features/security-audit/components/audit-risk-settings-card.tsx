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
import { Loader2, ShieldOff } from 'lucide-react'
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { useUpdateOption } from '@/features/system-settings/hooks/use-update-option'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import type { RiskControlRuntime } from './audit-risk-control-tab'

/**
 * Client-side copies of the backend `AuditRisk*` constants. They exist only to
 * give the operator an inline reason before a save round-trip; the server
 * re-validates every value against its own constants before storing it.
 */
const AUTO_BAN_THRESHOLD_MIN = 1
const AUTO_BAN_THRESHOLD_MAX = 1000
const AUTO_BAN_WINDOW_MIN_SECONDS = 60
const AUTO_BAN_WINDOW_MAX_SECONDS = 30 * 24 * 3600
const PREHASH_MIN_LENGTH_MIN = 8
const PREHASH_MIN_LENGTH_MAX = 4096

const AUTO_BAN_ENABLED_KEY = 'security_audit.auto_ban_enabled'
const AUTO_BAN_THRESHOLD_KEY = 'security_audit.auto_ban_threshold'
const AUTO_BAN_WINDOW_SECONDS_KEY = 'security_audit.auto_ban_window_seconds'
const PREHASH_MIN_LENGTH_KEY = 'security_audit.prehash_min_length'

type WindowUnit = 'minute' | 'hour' | 'day'

const WINDOW_UNIT_SECONDS: Record<WindowUnit, number> = {
  minute: 60,
  hour: 3600,
  day: 86400,
}

/** Pick the largest unit that divides the saved window exactly. */
function splitWindowSeconds(seconds: number): {
  value: number
  unit: WindowUnit
} {
  if (seconds > 0 && seconds % WINDOW_UNIT_SECONDS.day === 0) {
    return { value: seconds / WINDOW_UNIT_SECONDS.day, unit: 'day' }
  }
  if (seconds > 0 && seconds % WINDOW_UNIT_SECONDS.hour === 0) {
    return { value: seconds / WINDOW_UNIT_SECONDS.hour, unit: 'hour' }
  }
  return {
    value: Math.round(seconds / WINDOW_UNIT_SECONDS.minute),
    unit: 'minute',
  }
}

/**
 * Human window text with Intl unit inflection, for badges and the confirm
 * dialog. A window that is not a whole minute is shown in seconds so the
 * badge never claims a different policy than the server enforces.
 */
function formatWindowSeconds(
  seconds: number,
  locale: string | undefined
): string {
  if (seconds % 60 !== 0) {
    return new Intl.NumberFormat(locale, {
      style: 'unit',
      unit: 'second',
      unitDisplay: 'long',
      maximumFractionDigits: 0,
    }).format(seconds)
  }
  const split = splitWindowSeconds(seconds)
  return new Intl.NumberFormat(locale, {
    style: 'unit',
    unit: split.unit,
    unitDisplay: 'long',
    maximumFractionDigits: 0,
  }).format(split.value)
}

interface RiskSettingsDraft {
  enabled: boolean
  threshold: string
  windowValue: string
  windowUnit: WindowUnit
  prehashMinLength: string
}

function draftFromRuntime(runtime: RiskControlRuntime): RiskSettingsDraft {
  const window = splitWindowSeconds(runtime.auto_ban.window_seconds)
  return {
    enabled: runtime.auto_ban.enabled,
    threshold: String(runtime.auto_ban.threshold),
    windowValue: String(window.value),
    windowUnit: window.unit,
    prehashMinLength: String(runtime.prehash.min_length),
  }
}

interface ParsedRiskSettings {
  enabled: boolean
  threshold: number
  windowSeconds: number
  prehashMinLength: number
}

/** Parse and range-check the draft, naming every offending field. */
function parseRiskSettingsDraft(
  draft: RiskSettingsDraft,
  t: (key: string, options?: Record<string, unknown>) => string,
  locale?: string
): {
  settings?: ParsedRiskSettings
  errors: Partial<Record<'threshold' | 'window' | 'prehash', string>>
} {
  const errors: Partial<Record<'threshold' | 'window' | 'prehash', string>> = {}
  const threshold = Number(draft.threshold)
  if (
    draft.threshold.trim() === '' ||
    !Number.isInteger(threshold) ||
    threshold < AUTO_BAN_THRESHOLD_MIN ||
    threshold > AUTO_BAN_THRESHOLD_MAX
  ) {
    errors.threshold = t('Enter a whole number between {{min}} and {{max}}.', {
      min: formatNumber(AUTO_BAN_THRESHOLD_MIN, locale),
      max: formatNumber(AUTO_BAN_THRESHOLD_MAX, locale),
    })
  }
  const windowAmount = Number(draft.windowValue)
  const windowSeconds = windowAmount * WINDOW_UNIT_SECONDS[draft.windowUnit]
  if (
    draft.windowValue.trim() === '' ||
    !Number.isInteger(windowAmount) ||
    windowAmount <= 0 ||
    windowSeconds < AUTO_BAN_WINDOW_MIN_SECONDS ||
    windowSeconds > AUTO_BAN_WINDOW_MAX_SECONDS
  ) {
    if (draft.windowUnit === 'minute') {
      errors.window = t(
        'Enter a whole number between {{min}} and {{max}} minutes.',
        {
          min: formatNumber(AUTO_BAN_WINDOW_MIN_SECONDS / 60, locale),
          max: formatNumber(AUTO_BAN_WINDOW_MAX_SECONDS / 60, locale),
        }
      )
    } else if (draft.windowUnit === 'hour') {
      errors.window = t(
        'Enter a whole number between {{min}} and {{max}} hours.',
        {
          min: formatNumber(AUTO_BAN_WINDOW_MIN_SECONDS / 3600, locale),
          max: formatNumber(AUTO_BAN_WINDOW_MAX_SECONDS / 3600, locale),
        }
      )
    } else {
      errors.window = t(
        'Enter a whole number between {{min}} and {{max}} days.',
        {
          min: formatNumber(1, locale),
          max: formatNumber(AUTO_BAN_WINDOW_MAX_SECONDS / 86400, locale),
        }
      )
    }
  }
  const prehashMinLength = Number(draft.prehashMinLength)
  if (
    draft.prehashMinLength.trim() === '' ||
    !Number.isInteger(prehashMinLength) ||
    prehashMinLength < PREHASH_MIN_LENGTH_MIN ||
    prehashMinLength > PREHASH_MIN_LENGTH_MAX
  ) {
    errors.prehash = t('Enter a whole number between {{min}} and {{max}}.', {
      min: formatNumber(PREHASH_MIN_LENGTH_MIN, locale),
      max: formatNumber(PREHASH_MIN_LENGTH_MAX, locale),
    })
  }
  if (Object.keys(errors).length > 0) return { errors }
  return {
    settings: {
      enabled: draft.enabled,
      threshold,
      windowSeconds,
      prehashMinLength,
    },
    errors,
  }
}

function riskSettingsDirty(
  draft: RiskSettingsDraft,
  saved: RiskSettingsDraft
): boolean {
  return (
    draft.enabled !== saved.enabled ||
    draft.threshold !== saved.threshold ||
    draft.windowValue !== saved.windowValue ||
    draft.windowUnit !== saved.windowUnit ||
    draft.prehashMinLength !== saved.prehashMinLength
  )
}

/**
 * A proposed ban policy is stricter when it bans sooner (shorter window), on
 * fewer violations (lower threshold), or turns the policy on.
 */
function isStricterBan(
  next: ParsedRiskSettings,
  saved: ParsedRiskSettings
): boolean {
  if (next.enabled && !saved.enabled) return true
  if (!next.enabled) return false
  if (next.threshold < saved.threshold) return true
  return next.windowSeconds < saved.windowSeconds
}

/**
 * The C3 auto-ban and C4 prehash admission settings card. Saving goes through
 * the ordinary audited option batch (`PUT /api/option/batch`), which validates
 * each value against the backend constants, writes the settings audit record
 * and replicates to every node. Only fields the operator actually changed are
 * sent, so a saved window that is not a whole minute is never silently rounded
 * by an unrelated edit. Enabling auto-ban, or tightening an enabled policy,
 * passes one explicit consequence confirmation; no extra step-up beyond what
 * the backend already requires.
 */
export function AuditRiskSettingsCard(props: {
  runtime: RiskControlRuntime | undefined
  query: { isPending: boolean; isError: boolean }
  onSaved: () => Promise<unknown>
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const role = useAuthStore((state) => state.auth.user?.role ?? 0)
  // The batch write is root-only server-side, matching the IP recording
  // policy card: a non-root audit reader sees the values without a control.
  const canWrite = role >= ROLE.SUPER_ADMIN
  const updateOption = useUpdateOption()
  // Only the operator's own edits, never a full copy of the saved policy.
  // `value` layers this patch over the latest runtime so a value someone else
  // changed and saved in the meantime is never written back by this form.
  const [patch, setPatch] = useState<Partial<RiskSettingsDraft>>({})
  const [confirmEnable, setConfirmEnable] = useState<ParsedRiskSettings | null>(
    null
  )
  const autoBanSwitchLabelId = useId()
  const thresholdErrorId = useId()
  const windowErrorId = useId()
  const prehashErrorId = useId()

  const runtime = props.runtime
  const saved = runtime ? draftFromRuntime(runtime) : null
  const value = saved ? { ...saved, ...patch } : null
  const { settings: parsed, errors } = value
    ? parseRiskSettingsDraft(value, t, locale)
    : {
        settings: undefined,
        errors: {} as Partial<
          Record<'threshold' | 'window' | 'prehash', string>
        >,
      }
  const dirty =
    value !== null && saved !== null && riskSettingsDirty(value, saved)
  const valid = parsed !== undefined && Object.keys(errors).length === 0
  const saving = updateOption.isPending

  const patchDraft = (next: Partial<RiskSettingsDraft>) => {
    if (!canWrite || saving || !value || !saved) return
    const merged = { ...patch, ...next }
    // A window edit keeps the operator's value and unit together in the
    // patch so the pair is never split between an edit and a later unit
    // change.
    if (next.windowValue !== undefined || next.windowUnit !== undefined) {
      merged.windowValue = value.windowValue
      merged.windowUnit = value.windowUnit
      Object.assign(merged, next)
    }
    // Compare the effective value against the latest saved policy so undoing
    // an edit drops it from the request body. The window value and unit only
    // leave the patch together: dropping just one would let a later unit
    // change elsewhere re-interpret the kept half (1 hour edited to 2 must
    // not become 2 days after someone saves a 3-day window).
    const effective = { ...saved, ...merged }
    const windowTouched =
      merged.windowValue !== undefined || merged.windowUnit !== undefined
    for (const key of Object.keys(merged) as (keyof RiskSettingsDraft)[]) {
      if (key === 'windowValue' || key === 'windowUnit') continue
      if (effective[key] === saved[key]) delete merged[key]
    }
    if (
      windowTouched &&
      effective.windowValue === saved.windowValue &&
      effective.windowUnit === saved.windowUnit
    ) {
      delete merged.windowValue
      delete merged.windowUnit
    }
    setPatch(merged)
  }

  const savedParsedRaw = saved
    ? parseRiskSettingsDraft(saved, t, locale).settings
    : null
  // The display rounds a non-minute window, so re-derive the saved window
  // from the runtime's exact seconds. Otherwise a 90-second window reads as
  // 120 here and a threshold-only widening would look stricter than the saved
  // policy.
  const exactWindowSeconds = runtime?.auto_ban.window_seconds
  const savedParsed =
    savedParsedRaw && exactWindowSeconds !== undefined
      ? { ...savedParsedRaw, windowSeconds: exactWindowSeconds }
      : savedParsedRaw

  // Same rounding on the parsed draft: only trust its window when the
  // operator edited the window fields, else use the exact runtime seconds.
  const windowEdited =
    patch.windowValue !== undefined || patch.windowUnit !== undefined
  const effectiveParsed =
    parsed && exactWindowSeconds !== undefined && !windowEdited
      ? { ...parsed, windowSeconds: exactWindowSeconds }
      : parsed

  const save = async (settings: ParsedRiskSettings) => {
    if (!savedParsed) return
    const updates: { key: string; value: string | boolean | number }[] = []
    if (settings.enabled !== savedParsed.enabled) {
      updates.push({ key: AUTO_BAN_ENABLED_KEY, value: settings.enabled })
    }
    if (settings.threshold !== savedParsed.threshold) {
      updates.push({ key: AUTO_BAN_THRESHOLD_KEY, value: settings.threshold })
    }
    if (settings.windowSeconds !== savedParsed.windowSeconds) {
      updates.push({
        key: AUTO_BAN_WINDOW_SECONDS_KEY,
        value: settings.windowSeconds,
      })
    }
    if (settings.prehashMinLength !== savedParsed.prehashMinLength) {
      updates.push({
        key: PREHASH_MIN_LENGTH_KEY,
        value: settings.prehashMinLength,
      })
    }
    if (updates.length === 0) return
    try {
      await updateOption.mutateAsync(updates)
      // Refetch first so the inputs never flash back to the pre-save value,
      // then drop the local patch.
      await props.onSaved()
      setPatch({})
    } catch {
      // useUpdateOption already surfaced the server error toast.
    }
  }

  const submit = () => {
    if (!canWrite || !valid || !value || !parsed || !savedParsed || !dirty) {
      return
    }
    if (saving) return
    if (isStricterBan(effectiveParsed ?? parsed, savedParsed)) {
      setConfirmEnable(effectiveParsed ?? parsed)
      return
    }
    void save(effectiveParsed ?? parsed)
  }

  const confirmIsEnable =
    confirmEnable !== null &&
    savedParsed !== null &&
    savedParsed !== undefined &&
    !savedParsed.enabled
  return (
    <section
      role='region'
      aria-label={t('Automatic ban')}
      className='bg-card rounded-xl border p-3 sm:p-4'
    >
      <h3 className='flex items-center gap-1.5 text-sm font-semibold'>
        <ShieldOff className='size-4' />
        {t('Automatic ban')}
      </h3>
      {props.query.isPending && (
        <div
          role='status'
          aria-label={t('Automatic ban')}
          aria-busy='true'
          className='mt-2'
        >
          <div className='bg-muted h-5 w-32 animate-pulse rounded-md' />
        </div>
      )}
      {props.query.isError && (
        <div className='mt-2'>
          <StatusBadge
            label={t('Not available')}
            variant='neutral'
            copyable={false}
          />
        </div>
      )}
      {runtime && value && !props.query.isPending && !props.query.isError && (
        <>
          <div className='mt-2 flex flex-wrap items-center gap-1.5'>
            <StatusBadge
              label={runtime.auto_ban.enabled ? t('Enabled') : t('Off')}
              variant={runtime.auto_ban.enabled ? 'danger' : 'neutral'}
              copyable={false}
            />
            {runtime.auto_ban.enabled && (
              <span className='text-muted-foreground text-xs'>
                {t('{{count}} confirmed violations within {{window}}', {
                  count: formatNumber(runtime.auto_ban.threshold, locale),
                  window: formatWindowSeconds(
                    runtime.auto_ban.window_seconds,
                    locale
                  ),
                })}
              </span>
            )}
          </div>
          <p className='text-muted-foreground mt-2 text-xs'>
            {runtime.auto_ban.enabled
              ? t(
                  'Only confirmed violations count toward the threshold; suspicion alone never bans an account.'
                )
              : t(
                  'Automatic ban is off until an operator enables it. Only confirmed violations count toward the threshold; suspicion alone never bans an account.'
                )}
          </p>

          <div className='mt-3 space-y-3 border-t pt-3'>
            <label className='flex min-w-0 items-center justify-between gap-2 text-xs'>
              <span className='space-y-0.5'>
                <span className='block font-medium' id={autoBanSwitchLabelId}>
                  {t('Enable automatic ban')}
                </span>
                <span className='text-muted-foreground block'>
                  {t('Ban accounts after repeated confirmed violations.')}
                </span>
              </span>
              <Switch
                aria-labelledby={autoBanSwitchLabelId}
                checked={value.enabled}
                disabled={!canWrite || saving}
                onCheckedChange={(checked) =>
                  patchDraft({ enabled: checked === true })
                }
              />
            </label>

            <div className='grid gap-2 sm:grid-cols-2'>
              <label className='space-y-1 text-xs'>
                <span className='text-muted-foreground block font-medium'>
                  {t('Confirmed violations before a ban')}
                </span>
                <Input
                  aria-label={t('Confirmed violations before a ban')}
                  aria-invalid={errors.threshold ? true : undefined}
                  aria-describedby={
                    errors.threshold ? thresholdErrorId : undefined
                  }
                  type='number'
                  min={AUTO_BAN_THRESHOLD_MIN}
                  max={AUTO_BAN_THRESHOLD_MAX}
                  step={1}
                  className='h-8 text-sm'
                  value={value.threshold}
                  disabled={!canWrite || saving}
                  onChange={(event) =>
                    patchDraft({ threshold: event.target.value })
                  }
                />
                {errors.threshold ? (
                  <span
                    id={thresholdErrorId}
                    className='text-destructive block text-xs'
                  >
                    {errors.threshold}
                  </span>
                ) : (
                  <span className='text-muted-foreground block text-xs'>
                    {t('Range {{min}}–{{max}}', {
                      min: AUTO_BAN_THRESHOLD_MIN,
                      max: formatNumber(AUTO_BAN_THRESHOLD_MAX, locale),
                    })}
                  </span>
                )}
              </label>

              <div className='space-y-1 text-xs'>
                <span className='text-muted-foreground block font-medium'>
                  {t('Violation window')}
                </span>
                <div className='flex items-stretch gap-1'>
                  <Input
                    aria-label={t('Violation window')}
                    aria-invalid={errors.window ? true : undefined}
                    aria-describedby={errors.window ? windowErrorId : undefined}
                    type='number'
                    min={1}
                    step={1}
                    className='h-8 min-w-0 flex-1 text-sm'
                    value={value.windowValue}
                    disabled={!canWrite || saving}
                    onChange={(event) =>
                      patchDraft({ windowValue: event.target.value })
                    }
                  />
                  <NativeSelect
                    aria-label={t('Violation window unit')}
                    className='h-8'
                    value={value.windowUnit}
                    disabled={!canWrite || saving}
                    onChange={(event) =>
                      patchDraft({
                        windowUnit: event.target.value as WindowUnit,
                      })
                    }
                  >
                    <NativeSelectOption value='minute'>
                      {t('Minutes')}
                    </NativeSelectOption>
                    <NativeSelectOption value='hour'>
                      {t('Hours')}
                    </NativeSelectOption>
                    <NativeSelectOption value='day'>
                      {t('Days')}
                    </NativeSelectOption>
                  </NativeSelect>
                </div>
                {errors.window ? (
                  <span
                    id={windowErrorId}
                    className='text-destructive block text-xs'
                  >
                    {errors.window}
                  </span>
                ) : (
                  <span className='text-muted-foreground block text-xs'>
                    {t('One minute up to 30 days')}
                  </span>
                )}
              </div>
            </div>

            <label className='space-y-1 text-xs'>
              <span className='text-muted-foreground block font-medium'>
                {t('Minimum flagged message length')}
              </span>
              <Input
                aria-label={t('Minimum flagged message length')}
                aria-invalid={errors.prehash ? true : undefined}
                aria-describedby={errors.prehash ? prehashErrorId : undefined}
                type='number'
                min={PREHASH_MIN_LENGTH_MIN}
                max={PREHASH_MIN_LENGTH_MAX}
                step={1}
                className='h-8 w-40 text-sm'
                value={value.prehashMinLength}
                disabled={!canWrite || saving}
                onChange={(event) =>
                  patchDraft({ prehashMinLength: event.target.value })
                }
              />
              {errors.prehash ? (
                <span
                  id={prehashErrorId}
                  className='text-destructive block text-xs'
                >
                  {errors.prehash}
                </span>
              ) : (
                <span className='text-muted-foreground block text-xs'>
                  {t(
                    'Characters a confirmed message needs before its digest enters the global flagged list. Range {{min}}–{{max}}.',
                    {
                      min: PREHASH_MIN_LENGTH_MIN,
                      max: formatNumber(PREHASH_MIN_LENGTH_MAX, locale),
                    }
                  )}
                </span>
              )}
            </label>

            <div className='flex flex-wrap items-center gap-2'>
              <Button
                type='button'
                size='sm'
                className='gap-1'
                disabled={!canWrite || !dirty || !valid || saving}
                onClick={submit}
              >
                {saving && <Loader2 className='size-3.5 animate-spin' />}
                {t('Save risk control settings')}
              </Button>
              {!canWrite && (
                <span className='text-muted-foreground text-xs'>
                  {t(
                    'Only a root administrator can change risk control settings.'
                  )}
                </span>
              )}
            </div>
          </div>
        </>
      )}

      <ConfirmDialog
        open={confirmEnable !== null}
        onOpenChange={(open) => {
          if (!open) setConfirmEnable(null)
        }}
        title={
          confirmIsEnable
            ? t('Enable automatic ban')
            : t('Save risk control settings')
        }
        desc={
          confirmEnable
            ? t(
                'An account with {{count}} confirmed violations within {{window}} is banned automatically and can no longer sign in or use its keys. A root administrator can unban it from the banned accounts list. Enabling writes an audit record and applies on every node.',
                {
                  count: formatNumber(confirmEnable.threshold, locale),
                  window: formatWindowSeconds(
                    confirmEnable.windowSeconds,
                    locale
                  ),
                }
              )
            : ''
        }
        destructive
        isLoading={saving}
        confirmText={
          confirmIsEnable
            ? t('Enable automatic ban')
            : t('Save risk control settings')
        }
        handleConfirm={() => {
          if (!confirmEnable) return
          setConfirmEnable(null)
          void save(confirmEnable)
        }}
      />
    </section>
  )
}
