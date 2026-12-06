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
import { ChevronRight } from 'lucide-react'
import { memo, useMemo, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader } from '@/components/ui/card'
import { toIntlLocale } from '@/i18n/languages'
import { formatCompactNumber } from '@/lib/format'
import { getLobeIcon } from '@/lib/lobe-icon'
import { cn } from '@/lib/utils'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { DEFAULT_TOKEN_UNIT } from '../constants'
import { useBillingTime } from '../hooks/use-billing-time'
import {
  getCardExamplePrice,
  getDynamicDisplayGroupRatio,
  getDynamicPriceUnitLabelKey,
  getDynamicPricingSummary,
  isUnconfiguredTaskUsageModel,
} from '../lib/dynamic-price'
import { parseTags } from '../lib/filters'
import { isTokenBasedModel } from '../lib/model-helpers'
import { withBasePricing } from '../lib/plugin-pricing'
import { formatPrice, formatRequestPrice } from '../lib/price'
import { taskPriceLabel, taskUsageUnitLabel } from '../lib/task-price-display'
import type { PricingModel, PriceType, TokenUnit } from '../types'
import { ModelBillingModeBadge } from './model-billing-mode-badge'
import { ModelPerfBadge, type ModelPerfBadgeData } from './model-perf-badge'

export interface ModelCardProps {
  model: PricingModel
  onClick: (modelName: string) => void
  priceRate?: number
  usdExchangeRate?: number
  tokenUnit?: TokenUnit
  showRechargePrice?: boolean
  selectedGroup?: string
  perf?: ModelPerfBadgeData
}

export const ModelCard = memo(function ModelCard(props: ModelCardProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const tokenUnit = props.tokenUnit ?? DEFAULT_TOKEN_UNIT
  const priceRate = props.priceRate ?? 1
  const usdExchangeRate = props.usdExchangeRate ?? 1
  const showRechargePrice = props.showRechargePrice ?? false
  // Prices summarise the model-level price when ordinary requests pay it.
  const model = useMemo(() => withBasePricing(props.model), [props.model])
  const isTokenBased = isTokenBasedModel(model)
  const tokenUnitLabel = tokenUnit === 'K' ? '1K' : '1M'
  const tags = parseTags(props.model.tags)
  const groups = props.model.enable_groups || []
  const endpoints = props.model.supported_endpoint_types || []
  const modelIconKey = props.model.icon || props.model.vendor_icon
  const modelIcon = modelIconKey ? getLobeIcon(modelIconKey, 28) : null
  const initial = props.model.model_name?.charAt(0).toUpperCase() || '?'
  const isUnconfiguredTaskUsage = isUnconfiguredTaskUsageModel(model)
  const billingTime = useBillingTime(model.billing_expr)
  const currency = useSystemConfigStore((state) => state.config.currency)
  const dynamicPriceOptions = useMemo(
    () => ({
      now: billingTime === undefined ? undefined : new Date(billingTime),
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
      groupRatioMultiplier: getDynamicDisplayGroupRatio(
        model,
        props.selectedGroup
      ),
    }),
    [
      model,
      props.selectedGroup,
      billingTime,
      tokenUnit,
      showRechargePrice,
      priceRate,
      usdExchangeRate,
    ]
  )
  const dynamicSummary = useMemo(
    () => getDynamicPricingSummary(model, dynamicPriceOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicPriceOptions, currency]
  )
  const cardExamplePrice = useMemo(
    () => getCardExamplePrice(model, dynamicPriceOptions),
    // Currency is read indirectly by the price formatter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [model, dynamicPriceOptions, currency]
  )
  let priceSummary: ReactNode
  if (dynamicSummary) {
    const cacheReadEntries = dynamicSummary.secondaryEntries.filter(
      (entry) => entry.field === 'cacheReadPrice' && entry.unit === 'token'
    )
    if (dynamicSummary.isSpecialExpression) {
      priceSummary = (
        <div className='min-w-0 basis-full'>
          <span className='text-warning'>
            {t('Special billing expression')}
          </span>
          <code className='text-muted-foreground mt-1 line-clamp-2 block font-mono text-xs break-all'>
            {dynamicSummary.rawExpression}
          </code>
        </div>
      )
    } else if (
      dynamicSummary.primaryEntries.length > 0 ||
      cacheReadEntries.length > 0
    ) {
      priceSummary = (
        <>
          {[
            dynamicSummary.primaryEntries.slice(
              0,
              dynamicSummary.providerCount ? 2 : undefined
            ),
            cacheReadEntries,
          ]
            .flat()
            .map((entry) => {
              const unitLabelKey = getDynamicPriceUnitLabelKey(entry)
              const unitLabel = taskUsageUnitLabel(
                entry,
                i18n.language,
                unitLabelKey ? t(unitLabelKey) : tokenUnitLabel
              )
              let label: ReactNode = null
              if (entry.labelKind !== 'schema') {
                label = t(entry.shortLabel)
              } else {
                label = taskPriceLabel(
                  entry.description,
                  entry.shortLabel,
                  i18n.language
                )
              }
              return (
                <div
                  key={entry.key}
                  className={cn(
                    'flex min-w-0 flex-wrap items-baseline gap-x-1',
                    dynamicSummary.isTaskUsage && 'basis-full'
                  )}
                >
                  {label && (
                    <span className='text-muted-foreground text-sm break-words whitespace-normal'>
                      {label}
                    </span>
                  )}
                  <span className='flex flex-wrap items-baseline gap-x-1 font-mono text-sm font-semibold tabular-nums'>
                    <span>{entry.formattedRange ?? entry.formatted}</span>
                    <span className='text-muted-foreground text-xs font-normal whitespace-nowrap'>
                      {' '}
                      / {unitLabel}
                    </span>
                  </span>
                </div>
              )
            })}
          {dynamicSummary.isTimePricing && (
            <span className='text-muted-foreground basis-full text-xs'>
              {t('Current period price')}
            </span>
          )}
          {dynamicSummary.isMixedBilling && (
            <span className='text-muted-foreground basis-full text-xs'>
              {t('Token or per-call pricing')}
            </span>
          )}
          {cardExamplePrice && (
            <span className='text-muted-foreground basis-full text-xs break-words'>
              {cardExamplePrice.label} ≈ {cardExamplePrice.formatted}
            </span>
          )}
          {dynamicSummary.isTaskUsage &&
            dynamicSummary.tierCount > 1 &&
            dynamicSummary.tier?.label &&
            !dynamicSummary.primaryEntries.some(
              (entry) => entry.formattedRange
            ) && (
              <span className='text-muted-foreground basis-full text-xs break-words'>
                ({dynamicSummary.tier.label})
              </span>
            )}
        </>
      )
    } else {
      priceSummary = (
        <span className='text-muted-foreground basis-full'>
          {dynamicSummary.hasUnconfiguredProviders
            ? t('Usage-based billing · price not configured')
            : t('Dynamic Pricing')}
        </span>
      )
    }
  } else if (isUnconfiguredTaskUsage) {
    priceSummary = (
      <span className='text-muted-foreground basis-full'>
        {t('Usage-based billing · price not configured')}
      </span>
    )
  } else if (isTokenBased) {
    const prices: { type: PriceType; label: string }[] = [
      { type: 'input', label: t('Input') },
      { type: 'output', label: t('Output') },
      ...(model.cache_ratio != null
        ? [{ type: 'cache' as const, label: t('Cached') }]
        : []),
    ]
    priceSummary = prices.map((price) => (
      <div
        key={price.type}
        className='flex min-w-0 flex-wrap items-baseline gap-x-1'
      >
        <span className='text-muted-foreground text-sm'>{price.label}</span>
        <span className='font-mono text-sm font-semibold tabular-nums'>
          {formatPrice(
            model,
            price.type,
            tokenUnit,
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            props.selectedGroup
          )}
          <span className='text-muted-foreground text-xs font-normal'>
            {' '}
            / {tokenUnitLabel}
          </span>
        </span>
      </div>
    ))
  } else {
    priceSummary = (
      <div className='flex min-w-0 flex-wrap items-baseline gap-x-1'>
        <span className='font-mono text-sm font-semibold tabular-nums'>
          {formatRequestPrice(
            model,
            showRechargePrice,
            priceRate,
            usdExchangeRate,
            props.selectedGroup
          )}
          <span className='text-muted-foreground text-xs font-normal'>
            {' '}
            / {t('request')}
          </span>
        </span>
      </div>
    )
  }

  return (
    <Card className='hover:border-primary/30 @container/model-card h-full min-w-0 gap-0 border p-3 ring-0 transition-colors sm:p-5'>
      <CardHeader className='grid grid-cols-[auto_minmax(0,1fr)_auto] items-start gap-x-2.5 gap-y-1 px-0 sm:gap-x-3'>
        <div
          aria-hidden
          className='bg-muted/40 flex size-9 shrink-0 items-center justify-center rounded-lg sm:size-10 sm:rounded-xl @min-[360px]/model-card:row-span-2'
        >
          {modelIcon || (
            <span className='text-muted-foreground text-sm font-bold'>
              {initial}
            </span>
          )}
        </div>
        <h3
          className='text-foreground min-w-0 truncate font-mono text-[15px] leading-tight font-bold'
          title={props.model.model_name}
        >
          {props.model.model_name}
        </h3>
        <div className='flex shrink-0 items-center gap-1.5'>
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='text-muted-foreground h-auto gap-1 px-2 py-1 text-xs sm:px-2.5 sm:py-1.5'
            onClick={() => props.onClick(props.model.model_name || '')}
          >
            {t('Details')}
            <ChevronRight aria-hidden className='size-3.5' />
          </Button>
          <CopyButton
            value={props.model.model_name}
            tooltip={t('Copy model name')}
            variant='outline'
            className='text-muted-foreground size-7 rounded-md p-1.5'
            iconClassName='size-3.5'
          />
        </div>
        <div
          role='group'
          aria-label={t('Pricing')}
          className='col-span-full flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-0.5 text-sm sm:gap-x-3 @min-[360px]/model-card:col-span-2 @min-[360px]/model-card:col-start-2'
        >
          {priceSummary}
          {dynamicSummary?.providerCount && (
            <span className='text-muted-foreground basis-full text-xs break-words'>
              {t('{{count}} providers', {
                count: dynamicSummary.providerCount,
              })}
              {dynamicSummary.hasUnconfiguredProviders &&
                ` · ${t('Not configured for some providers')}`}
            </span>
          )}
        </div>
      </CardHeader>
      <CardContent className='flex flex-1 flex-col px-0'>
        <div className='mt-2 flex flex-1 flex-col gap-1 sm:mt-4'>
          <p className='text-muted-foreground line-clamp-1 text-[13px] leading-relaxed break-words sm:line-clamp-2 sm:min-h-[2.5rem]'>
            {props.model.description || t('No description available.')}
          </p>
          {tags.length > 0 && (
            <div
              role='group'
              aria-label={t('Tags')}
              className='text-muted-foreground flex min-w-0 items-baseline gap-1.5 text-xs'
            >
              <span className='shrink-0'>{t('Tags')}</span>
              <span className='truncate' title={tags.join(', ')}>
                {tags.slice(0, 2).join(', ')}
              </span>
              {tags.length > 2 && (
                <span className='shrink-0' title={tags.slice(2).join(', ')}>
                  +{tags.length - 2}
                </span>
              )}
            </div>
          )}
        </div>
        <div className='mt-2 grid min-w-0 grid-cols-1 items-start gap-x-2 gap-y-1 sm:mt-4 @min-[360px]/model-card:grid-cols-[minmax(0,1fr)_auto]'>
          <div
            role='group'
            aria-label={t('Model metadata')}
            className='flex min-w-0 flex-col gap-1'
          >
            <dl className='flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1'>
              {props.model.vendor_name && (
                <div className='min-w-0'>
                  <dt className='sr-only'>{t('Provider')}</dt>
                  <dd
                    className='text-muted-foreground truncate text-sm font-medium'
                    title={props.model.vendor_name}
                  >
                    {props.model.vendor_name}
                  </dd>
                </div>
              )}
              <div className='min-w-0'>
                <dt className='sr-only'>{t('Type')}</dt>
                <dd>
                  <ModelBillingModeBadge
                    model={props.model}
                    appearance='caption'
                    className='text-sm font-medium'
                  />
                </dd>
              </div>
            </dl>
            <dl className='text-muted-foreground flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-0.5 text-xs sm:gap-x-3 sm:gap-y-1'>
              {endpoints.length > 0 && (
                <div className='flex min-w-0 items-baseline gap-1'>
                  <dt className='sr-only'>{t('Endpoints')}</dt>
                  <dd className='flex min-w-0 items-baseline gap-1'>
                    <span className='truncate' title={endpoints.join(', ')}>
                      {endpoints.slice(0, 2).join(', ')}
                    </span>
                    {endpoints.length > 2 && (
                      <span
                        className='text-muted-foreground shrink-0'
                        title={endpoints.slice(2).join(', ')}
                      >
                        +{endpoints.length - 2}
                      </span>
                    )}
                  </dd>
                </div>
              )}
              {props.model.context_length != null &&
                Number.isFinite(props.model.context_length) &&
                props.model.context_length > 0 && (
                  <div className='min-w-0'>
                    <dt className='sr-only'>{t('Context')}</dt>
                    <dd className='whitespace-nowrap tabular-nums'>
                      {formatCompactNumber(props.model.context_length, locale)}{' '}
                      {t('tokens')}
                    </dd>
                  </div>
                )}
              {groups.length > 0 && (
                <div className='flex min-w-0 items-baseline gap-1'>
                  <dt className='sr-only'>{t('Groups')}</dt>
                  <dd className='flex min-w-0 items-baseline gap-1'>
                    <span className='truncate' title={groups.join(', ')}>
                      {groups[0]}
                    </span>
                    {groups.length > 1 && (
                      <span
                        className='shrink-0'
                        title={groups.slice(1).join(', ')}
                      >
                        +{groups.length - 1}
                      </span>
                    )}
                  </dd>
                </div>
              )}
            </dl>
          </div>
          <ModelPerfBadge
            perf={props.perf}
            onDetails={() => props.onClick(props.model.model_name)}
            className='mt-2 border-t pt-2 @min-[360px]/model-card:mt-0 @min-[360px]/model-card:border-t-0 @min-[360px]/model-card:pt-0'
          />
        </div>
      </CardContent>
    </Card>
  )
})
