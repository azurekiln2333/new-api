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
import { useTranslation } from 'react-i18next'

import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import {
  EgressCatalogMultiSelect,
  buildEgressRefOptions,
  useEgressCatalog,
} from '@/features/proxies/components/egress-catalog-select'
import { toIntlLocale } from '@/i18n/languages'

import {
  EGRESS_NODE_MODES,
  type EgressNodeMode,
  egressPolicyIssue,
  egressPolicyIssueText,
  parseChannelSettingPolicy,
} from '../lib/egress-node-policy'

const MODE_LABELS: Record<EgressNodeMode, string> = {
  direct: 'Direct connection',
  include: 'Only through selected nodes or groups',
  exclude: 'Avoid selected nodes or groups',
}

/**
 * Egress node policy fields (design-proxy-mihomo-egress.md §4).
 * The default selection stays "direct" without touching; switching back to
 * direct clears references and marks the policy as explicitly touched.
 * The catalog is read only for a root browser session; the channel drawer also
 * renders on pages that have no ProxySessionProvider.
 */
export function EgressNodePolicyFields(props: {
  idPrefix: string
  modeValue: EgressNodeMode | undefined
  refsValue: string[] | undefined
  touchedValue?: boolean
  disabled?: boolean
  /** Raw saved setting JSON, used to surface an invalid legacy policy. */
  storedSetting?: string
  onModeChange: (mode: EgressNodeMode) => void
  onRefsChange: (refs: string[]) => void
  onTouched: () => void
}) {
  const { t, i18n } = useTranslation()
  const catalog = useEgressCatalog(true)
  const mode = props.modeValue ?? 'direct'
  const refs = props.refsValue ?? []
  const touched = props.touchedValue === true
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language) ?? 'en'
  const directoryOptions = buildEgressRefOptions(
    catalog.groups,
    catalog.endpoints,
    t,
    locale
  )
  // The error shown here uses the same touched rule as the schema and the
  // drawer's pre-submit check: a touched form (any mode, direct included) is
  // validated from the visible selection; an untouched legacy record is
  // validated from its raw stored policy only when that policy is present.
  const stored =
    !touched && props.storedSetting
      ? parseChannelSettingPolicy(props.storedSetting)
      : null
  let issue = null
  if (stored) {
    issue = stored.issue
  } else if (touched) {
    issue = egressPolicyIssue({ mode, refs })
  }
  const errorText = issue ? egressPolicyIssueText(issue, t) : null

  return (
    <div className='space-y-3' data-egress-policy>
      <div className='space-y-2'>
        <label
          htmlFor={`${props.idPrefix}-egress-mode`}
          className='text-sm font-medium'
        >
          {t('Egress node policy')}
        </label>
        <Select
          value={mode}
          disabled={props.disabled}
          items={EGRESS_NODE_MODES.map((item) => ({
            value: item,
            label: t(MODE_LABELS[item]),
          }))}
          onValueChange={(value) => {
            const next = value as EgressNodeMode
            props.onTouched()
            props.onModeChange(next)
            if (next === 'direct') props.onRefsChange([])
          }}
        >
          <SelectTrigger
            id={`${props.idPrefix}-egress-mode`}
            aria-label={t('Egress node policy')}
            className='w-full'
          >
            <SelectValue />
          </SelectTrigger>
          <SelectContent alignItemWithTrigger={false}>
            {EGRESS_NODE_MODES.map((item) => (
              <SelectItem key={item} value={item}>
                {t(MODE_LABELS[item])}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <p className='text-muted-foreground text-xs'>
          {t(
            'Direct connection uses the server network. Include and exclude apply to cluster nodes registered by this deployment.'
          )}
        </p>
      </div>
      {mode !== 'direct' && (
        <div className='space-y-1'>
          <span className='text-sm font-medium'>
            {t('Egress nodes or region groups')}
          </span>
          <EgressCatalogMultiSelect
            id={`${props.idPrefix}-egress-refs`}
            ariaLabel={t('Egress nodes or region groups')}
            options={directoryOptions}
            selected={refs}
            onChange={(next) => {
              props.onTouched()
              props.onRefsChange(next)
            }}
            disabled={props.disabled}
            placeholder={t('Select egress nodes or groups')}
            emptyText={t('No egress nodes or groups available')}
            loading={catalog.isLoading}
            loadError={catalog.isError}
            incomplete={catalog.isIncomplete}
            complete={catalog.loaded}
            onRetry={catalog.refetch}
          />
        </div>
      )}
      {errorText && (
        <p className='text-destructive text-xs' role='alert'>
          {errorText}
        </p>
      )}
    </div>
  )
}
