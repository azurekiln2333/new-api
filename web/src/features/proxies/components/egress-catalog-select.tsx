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
import { useQuery } from '@tanstack/react-query'
import type { TFunction } from 'i18next'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { MultiSelect, type Option } from '@/components/multi-select'
import { formatNumber } from '@/lib/format'
import { SHOWN_IN_PLACE } from '@/lib/query-client'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  type EgressEndpoint,
  type EgressGroup,
  getEgressEndpoints,
  getEgressGroups,
} from '../egress-api'

export interface EgressCatalogOption extends Option {
  value: string
  label: string
  hint?: string
}

const EGRESS_PAGE_SIZE = 100

export function egressEndpointHint(
  endpoint: Pick<
    EgressEndpoint,
    'region' | 'exit_ip' | 'latency_ms' | 'eligible'
  >,
  t: TFunction,
  locale?: string
): string {
  const parts: string[] = []
  if (endpoint.region) parts.push(endpoint.region)
  if (endpoint.exit_ip) parts.push(endpoint.exit_ip)
  if (endpoint.latency_ms !== null && endpoint.latency_ms !== undefined) {
    parts.push(`${formatNumber(endpoint.latency_ms, locale)} ms`)
  }
  if (endpoint.eligible) parts.push(t('Online'))
  return parts.join(' · ')
}

/**
 * Session identity used in egress catalog cache keys. The catalog is root-only,
 * so a catalog loaded for one root session is never reused by another user,
 * administrator or session after logout or an account switch.
 */
export function useEgressCatalogKey(): readonly [string, string] | null {
  const userId = useAuthStore((state) => state.auth.user?.id)
  const role = useAuthStore((state) => state.auth.user?.role)
  const sid = useAuthStore((state) => state.auth.session?.sid)
  if (role !== ROLE.SUPER_ADMIN || !sid) return null
  return ['egress', `${userId ?? 0}:${role}:${sid}`] as const
}

export interface EgressCatalogReloadResult {
  ok: boolean
  groups: EgressGroup[]
}

/**
 * Reloads the catalog after a conflict and resolves only when the refetch
 * actually finished: `ok` is false on failure, and `groups` is then empty so
 * callers never treat cached data as the latest server state.
 */
export async function refetchCatalog(
  refetch: () => Promise<EgressCatalogReloadResult>
): Promise<EgressCatalogReloadResult> {
  try {
    return await refetch()
  } catch {
    return { ok: false, groups: [] }
  }
}

export interface EgressCatalogState {
  endpoints: EgressEndpoint[]
  groups: EgressGroup[]
  isLoading: boolean
  isError: boolean
  /** Why the endpoints or the groups could not be loaded. */
  error: Error | null
  /** True once both catalogs loaded a complete directory. Only then may a
   * saved ref be judged missing or an empty directory be shown as empty. */
  loaded: boolean
  /** True when the catalog could not be loaded completely (truncated page,
   * empty short page before total, or a failed page). */
  isIncomplete: boolean
  refetch: () => Promise<EgressCatalogReloadResult>
}

export interface EgressCatalogPolling {
  /** Milliseconds between endpoint refreshes; 0 or undefined disables it. */
  pollInterval?: number
  /** False while the tab or section is off screen: polling pauses. */
  visible?: boolean
}

export interface EgressCatalogQueryResult {
  ok: boolean
  groups: EgressGroup[]
}

async function loadAllEgressPages<T>(
  fetchPage: (
    p: number,
    pageSize: number,
    signal: AbortSignal
  ) => Promise<{ items: T[]; total: number }>,
  signal: AbortSignal
): Promise<{ items: T[]; total: number; complete: boolean }> {
  const items: T[] = []
  const seen = new Set<string>()
  let total = 0
  let complete = false
  // Keep loading while the reported total has not been reached. No silent
  // page cap: a short/empty page before total marks the catalog incomplete
  // instead of treating loaded-out members as unknown.
  for (let page = 1; ; page += 1) {
    if (signal.aborted) throw signal.reason
    const result = await fetchPage(page, EGRESS_PAGE_SIZE, signal)
    total = Math.max(total, result.total)
    for (const item of result.items) {
      const key = String((item as { id?: unknown }).id)
      if (seen.has(key)) continue
      seen.add(key)
      items.push(item)
    }
    if (items.length >= total) {
      complete = true
      break
    }
    if (result.items.length === 0) break
  }
  return { items, total, complete }
}

/** Shared egress catalog hook for the channel drawer and the proxies page. */
export function useEgressCatalog(
  enabled: boolean,
  polling?: EgressCatalogPolling
): EgressCatalogState {
  const identity = useEgressCatalogKey()
  // A root browser session is required; before it is known (or for any other
  // user) the catalog stays disabled and never queries the root-only API.
  const active = enabled && identity !== null
  const pollInterval = polling?.pollInterval ?? 0
  const pollVisible = polling?.visible ?? true
  const endpoints = useQuery({
    queryKey: ['egress-catalog', identity?.[1] ?? 'anonymous', 'endpoints'],
    enabled: active,
    queryFn: ({ signal }) =>
      loadAllEgressPages<EgressEndpoint>(
        (p, page_size, pageSignal) =>
          getEgressEndpoints(
            { p, page_size, kind: 'cluster_node' },
            pageSignal
          ),
        signal
      ),
    staleTime: pollInterval > 0 ? pollInterval : 30_000,
    // Probe results change on the server repeatedly; while the tab is visible
    // the list follows them. A hidden tab or an off-screen section stops
    // polling and resumes from the cached rows when it is visible again.
    refetchInterval: pollInterval > 0 && pollVisible ? pollInterval : false,
    refetchIntervalInBackground: false,
    retry: false,
    refetchOnWindowFocus: false,
    meta: SHOWN_IN_PLACE,
  })
  const groups = useQuery({
    queryKey: ['egress-catalog', identity?.[1] ?? 'anonymous', 'groups'],
    enabled: active,
    queryFn: ({ signal }) =>
      loadAllEgressPages<EgressGroup>(
        (p, page_size, pageSignal) =>
          getEgressGroups({ p, page_size }, pageSignal),
        signal
      ),
    staleTime: 30_000,
    retry: false,
    refetchOnWindowFocus: false,
    meta: SHOWN_IN_PLACE,
  })
  return {
    endpoints: active ? (endpoints.data?.items ?? []) : [],
    groups: active ? (groups.data?.items ?? []) : [],
    isLoading: active && (endpoints.isPending || groups.isPending),
    isError: active && (endpoints.isError || groups.isError),
    error: active ? (endpoints.error ?? groups.error) : null,
    loaded:
      active &&
      endpoints.status === 'success' &&
      groups.status === 'success' &&
      endpoints.data?.complete === true &&
      groups.data?.complete === true,
    isIncomplete:
      active &&
      (endpoints.data?.complete === false || groups.data?.complete === false),
    refetch: async () => {
      if (!active) return { ok: false, groups: [] }
      try {
        const [endpointResult, groupResult] = await Promise.all([
          endpoints.refetch(),
          groups.refetch(),
        ])
        const ok =
          endpointResult.status === 'success' &&
          groupResult.status === 'success'
        const groupData = groupResult.data
        return {
          ok: ok && groupData?.complete === true,
          groups: ok ? (groupData?.items ?? []) : [],
        }
      } catch {
        return { ok: false, groups: [] }
      }
    },
  }
}

function refOption(
  value: string,
  label: string,
  hint: string,
  t: TFunction
): EgressCatalogOption {
  return { value, label, hint: hint || t('Egress option') }
}

/**
 * Human-readable unavailable reason (design §3.1 stable codes). An eligible
 * endpoint shows "Online"; an explicitly offline/disabled one keeps the
 * reason visible next to its name instead of being silently offered.
 */
export function egressUnavailableReasonLabel(
  reason: string,
  t: TFunction
): string {
  switch (reason) {
    case 'stale':
      return t('Offline')
    case 'disabled':
      return t('Disabled')
    case 'missing_relay_url':
      return t('No relay address')
    case 'unhealthy':
      return t('Probe failed')
    case 'unknown':
      return t('Unknown state')
    default:
      return reason
  }
}

/** Builds selectable refs from the loaded catalog (complete directory). */
export function buildEgressRefOptions(
  groups: readonly EgressGroup[],
  endpoints: readonly EgressEndpoint[],
  t: TFunction,
  locale: string
): EgressCatalogOption[] {
  const groupOptions = groups.map((group) => {
    const parts = [
      t('Region group'),
      t('{{eligible}} / {{total}} nodes available', {
        eligible: group.eligible_count,
        total: group.endpoint_ids.length,
      }),
    ]
    if (!group.enabled) parts.push(t('Disabled'))
    if (group.bound_channel_count > 0) {
      parts.push(
        t('{{count}} channels bound', { count: group.bound_channel_count })
      )
    }
    return refOption(`group:${group.id}`, group.name, parts.join(' · '), t)
  })
  const endpointOptions = endpoints
    .filter((endpoint) => endpoint.kind === 'cluster_node')
    .map((endpoint) => {
      const reason = endpoint.eligible
        ? ''
        : egressUnavailableReasonLabel(
            endpoint.unavailable_reason || 'unknown',
            t
          )
      const base = egressEndpointHint(endpoint, t, locale)
      const hint = [reason, base].filter(Boolean).join(' · ')
      return refOption(
        `member:${endpoint.id}`,
        endpoint.name || endpoint.source_key,
        hint,
        t
      )
    })
  return [...groupOptions, ...endpointOptions]
}

/** Hint for a candidate shown by the channel drawer's node picker. */
export function egressNodeDirectoryOption(
  endpoint: EgressEndpoint,
  t: TFunction,
  locale?: string
): EgressCatalogOption {
  const parts = [
    endpoint.eligible
      ? t('Online')
      : egressUnavailableReasonLabel(
          endpoint.unavailable_reason || 'unknown',
          t
        ),
    egressEndpointHint(endpoint, t, locale),
  ]
  return refOption(
    `member:${endpoint.id}`,
    endpoint.name || endpoint.source_key,
    parts.filter(Boolean).join(' · '),
    t
  )
}

/**
 * Appends saved refs that are absent from the loaded directory so they remain
 * removable without binding a same-numbered entity. A ref is only labelled
 * "Reference not found" when `complete` is true (an authoritative directory
 * was loaded); while the directory is incomplete or failed the ref keeps its
 * raw value and a separate hint tells the admin it has not been loaded yet.
 */
export function egressRefsToOptions(
  refs: readonly string[],
  options: readonly EgressCatalogOption[],
  t: TFunction,
  complete = true
): EgressCatalogOption[] {
  const loaded = new Set(options.map((option) => option.value))
  const missing: EgressCatalogOption[] = []
  for (const ref of refs) {
    if (loaded.has(ref)) continue
    loaded.add(ref)
    if (!complete) {
      missing.push({ value: ref, label: ref, hint: '' })
      continue
    }
    const [prefix, id] = ref.split(':')
    const valid =
      (prefix === 'member' || prefix === 'group') && /^[1-9]\d*$/.test(id ?? '')
    if (!valid) {
      missing.push(refOption(ref, `${ref} (${t('Unknown reference')})`, '', t))
      continue
    }
    missing.push(refOption(ref, `${ref} (${t('Reference not found')})`, '', t))
  }
  return [...options, ...missing]
}

type EgressCatalogMultiSelectProps = {
  id: string
  ariaLabel: string
  options: EgressCatalogOption[]
  selected: string[]
  onChange: (values: string[]) => void
  disabled?: boolean
  placeholder: string
  emptyText: string
  /** Shown under the control when the catalog could not be loaded. */
  loadError?: boolean
  /** True when the catalog could not be loaded completely. */
  incomplete?: boolean
  onRetry?: () => void
  loading?: boolean
  /**
   * True only after an authoritative, complete directory was loaded. While
   * false, saved refs absent from `options` stay as raw values with a hint
   * and an empty list is not presented as an empty directory.
   */
  complete?: boolean
  /** Used only for numeric locale-aware formatting of endpoint hints. */
  locale?: string
  /**
   * Passed to MultiSelect so the directory can be searched by entity name
   * (e.g. typing "Hong Kong" finds group:7) while selection keeps the raw
   * ref value. Defaults to matching the merged option label.
   */
  itemToLabel?: (value: string) => string
  /** Secondary hint for the dropdown row; defaults to the merged hint. */
  itemToHint?: (value: string) => string | undefined
}

/**
 * Feature wrapper over the shared MultiSelect: the candidate list is the
 * complete directory (groups + cluster nodes), merged with saved refs that
 * are not present in it, so a fresh direct channel can select from zero and an
 * existing policy still offers every other candidate.
 */
export function EgressCatalogMultiSelect(props: EgressCatalogMultiSelectProps) {
  const { t } = useTranslation()
  const complete = props.complete ?? true
  const merged = useMemo(
    () => egressRefsToOptions(props.selected, props.options, t, complete),
    [props.selected, props.options, t, complete]
  )
  // Search by display name while still committing the raw ref value: each
  // option's value is its ID (member:12 / group:7) and its label is the name.
  // The option value is always the raw ref ID (member:12 / group:7); the
  // display name is only used for chips, dropdown rows and search text.
  const itemToLabel = useMemo(() => {
    const map = new Map<string, string>()
    for (const option of merged) map.set(option.value, option.label)
    return props.itemToLabel ?? ((value: string) => map.get(value) ?? value)
  }, [props.itemToLabel, merged])
  const itemToHint = useMemo(() => {
    const map = new Map<string, string>()
    for (const option of merged) {
      if (option.hint) map.set(option.value, option.hint)
    }
    return props.itemToHint ?? ((value: string) => map.get(value))
  }, [props.itemToHint, merged])
  const notLoaded = props.selected.some((ref) => {
    const found = merged.find((item) => item.value === ref)
    return found?.hint === ''
  })
  const selectedHints = [
    ...new Set(
      props.selected
        .map((ref) => merged.find((option) => option.value === ref)?.hint)
        .filter((hint): hint is string => Boolean(hint))
    ),
  ]
  let emptyText = props.emptyText
  if (props.loading) {
    emptyText = t('Loading egress catalog...')
  } else if (!complete) {
    emptyText = t('Egress catalog is not loaded yet')
  }
  return (
    <div className='min-w-0 space-y-1'>
      <MultiSelect
        id={props.id}
        options={merged}
        selected={props.selected}
        onChange={props.onChange}
        disabled={props.disabled}
        placeholder={props.placeholder}
        emptyText={emptyText}
        maxVisibleChips={8}
        ariaLabel={props.ariaLabel}
        itemToLabel={itemToLabel}
        itemToHint={itemToHint}
      />
      {props.selected.length === 0 &&
        merged.length === 0 &&
        !props.loading &&
        complete && (
          <p className='text-muted-foreground text-xs'>
            {t('No candidates are currently available')}
          </p>
        )}
      {selectedHints.length > 0 && (
        <p className='text-muted-foreground text-xs break-words'>
          {selectedHints.join(' · ')}
        </p>
      )}
      {notLoaded && (
        <p className='text-muted-foreground text-xs'>
          {t('Egress catalog is not loaded yet')}
        </p>
      )}
      {props.incomplete && (
        <p className='text-destructive text-xs' role='alert'>
          {t(
            'Egress catalog is incomplete: some nodes or groups were not loaded'
          )}
        </p>
      )}
      {props.loadError && (
        <div className='flex items-center gap-2 text-xs'>
          <span className='text-destructive'>
            {t('Failed to load egress catalog')}
          </span>
          {props.onRetry && (
            <button
              type='button'
              className='text-primary underline-offset-4 hover:underline'
              onClick={props.onRetry}
            >
              {t('Retry')}
            </button>
          )}
        </div>
      )}
      {props.loading && (
        <p className='text-muted-foreground text-xs'>
          {t('Loading egress catalog...')}
        </p>
      )}
    </div>
  )
}
