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
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import {
  GEMINI_UPSTREAM_AUTH_OPTIONS,
  UPSTREAM_ENDPOINT_LABEL_KEYS,
  UPSTREAM_ENDPOINTS,
  matchingEndpointPattern,
  validEndpointPattern,
  type UpstreamEndpoint,
} from '../../lib/upstream-endpoints'
import type { ChannelSettings } from '../../types'

type ModelEndpointEditorProps = {
  open: boolean
  model: string | null
  models: string[]
  channelEndpoints: ChannelSettings['supported_endpoints']
  modelEndpoints: ChannelSettings['model_endpoints']
  allowMessages: boolean
  geminiUpstreamAuth: ChannelSettings['gemini_upstream_auth']
  disabled?: boolean
  onOpenChange: (open: boolean) => void
  onSelectModel: (model: string) => void
  onChange: (rules: Record<string, UpstreamEndpoint>) => void
  onAuthChange: (value: '' | 'bearer') => void
}

type EndpointRow = { id: number; pattern: string; endpoint: UpstreamEndpoint }

export function ModelEndpointEditor(props: ModelEndpointEditorProps) {
  const { t } = useTranslation()
  const [rows, setRows] = useState<EndpointRow[]>(() =>
    Object.entries(props.modelEndpoints ?? {}).map(
      ([pattern, endpoint], id) => ({
        id,
        pattern,
        endpoint,
      })
    )
  )
  const nextId = useRef(rows.length)
  const model = props.model
  const [auth, setAuth] = useState(props.geminiUpstreamAuth)
  if (model === null) return null
  const endpoints = UPSTREAM_ENDPOINTS.filter(
    (endpoint) => props.allowMessages || endpoint !== 'messages'
  )
  const options = endpoints.map((value) => ({
    value,
    label: t(UPSTREAM_ENDPOINT_LABEL_KEYS[value]),
  }))
  const channelEndpoints = props.channelEndpoints ?? []
  const patterns = new Set<string>()
  const errors = rows.map(({ pattern }) => {
    if (!validEndpointPattern(pattern)) {
      return t('Use an exact model name or a prefix ending in a single *.')
    }
    if (patterns.has(pattern)) {
      return t('This model or prefix is already mapped.')
    }
    patterns.add(pattern)
    return ''
  })
  const rules = Object.fromEntries(
    rows.map(({ pattern, endpoint }) => [pattern, endpoint] as const)
  )
  const matched = matchingEndpointPattern(rules, model)
  const selected = matched === model ? rules[model] : undefined
  let inheritSource = t('Inherits existing routing')
  if (matched) {
    inheritSource = t('{{pattern}} → {{endpoint}}', {
      pattern: matched,
      endpoint: t(UPSTREAM_ENDPOINT_LABEL_KEYS[rules[matched]]),
    })
  } else if (channelEndpoints.length > 0) {
    inheritSource = t(
      'Inherits the channel upstream endpoints ({{endpoints}})',
      {
        endpoints: channelEndpoints
          .map((endpoint) => t(UPSTREAM_ENDPOINT_LABEL_KEYS[endpoint]))
          .join(', '),
      }
    )
  }
  const geminiReachable =
    channelEndpoints.includes('gemini') ||
    rows.some((row) => row.endpoint === 'gemini') ||
    props.geminiUpstreamAuth === 'bearer'
  const authValue = auth === 'bearer' ? 'bearer' : 'default'

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Model upstream endpoint')}
      description={t(
        'Exact names take priority over the longest matching prefix. Unmatched models use the default endpoints.'
      )}
      footer={
        <Button
          type='button'
          variant='outline'
          disabled={props.disabled || errors.some(Boolean)}
          onClick={() => {
            props.onChange(rules)
            if (auth !== props.geminiUpstreamAuth) {
              props.onAuthChange(auth === 'bearer' ? 'bearer' : '')
            }
            props.onOpenChange(false)
          }}
        >
          {t('Done')}
        </Button>
      }
    >
      <div className='grid gap-4'>
        {model && (
          <>
            <div className='grid gap-2'>
              <Label htmlFor='model-endpoint-model'>{t('Model')}</Label>
              <Select
                items={props.models.map((name) => ({
                  value: name,
                  label: name,
                }))}
                value={model}
                disabled={props.disabled}
                onValueChange={(value) => {
                  if (typeof value === 'string' && value) {
                    props.onSelectModel(value)
                  }
                }}
              >
                <SelectTrigger id='model-endpoint-model' className='w-full'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    {props.models.map((name) => (
                      <SelectItem key={name} value={name}>
                        {name}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </div>
            <div className='grid gap-2'>
              <Label htmlFor='model-endpoint-select'>
                {t('Upstream endpoint for {{model}}', { model })}
              </Label>
              <Select
                items={[{ value: 'inherit', label: t('Inherit') }, ...options]}
                value={selected ?? 'inherit'}
                disabled={props.disabled}
                onValueChange={(value) => {
                  if (value === 'inherit') {
                    setRows(rows.filter((row) => row.pattern !== model))
                    return
                  }
                  const endpoint = endpoints.find((item) => item === value)
                  if (!endpoint) return
                  if (selected) {
                    setRows(
                      rows.map((row) =>
                        row.pattern === model ? { ...row, endpoint } : row
                      )
                    )
                  } else {
                    setRows([
                      ...rows,
                      { id: nextId.current++, pattern: model, endpoint },
                    ])
                  }
                }}
              >
                <SelectTrigger id='model-endpoint-select' className='w-full'>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    <SelectItem value='inherit'>{t('Inherit')}</SelectItem>
                    {options.map((option) => (
                      <SelectItem key={option.value} value={option.value}>
                        {option.label}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
              {inheritSource && (
                <p className='text-muted-foreground text-sm'>{inheritSource}</p>
              )}
            </div>
          </>
        )}
        <section className='grid gap-3 border-t pt-4'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <h3 className='text-sm font-medium'>
              {t('Model endpoint mappings')}
            </h3>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={props.disabled}
              onClick={() =>
                setRows([
                  ...rows,
                  { id: nextId.current++, pattern: '', endpoint: 'chat' },
                ])
              }
            >
              {t('Add rule')}
            </Button>
          </div>
          {rows.map((row, index) => (
            <div key={row.id} className='grid min-w-0 gap-2'>
              <div className='grid min-w-0 gap-2 sm:grid-cols-[minmax(0,2fr)_minmax(0,3fr)_auto]'>
                <Input
                  aria-label={t('Model or prefix')}
                  placeholder='gemini-*'
                  value={row.pattern}
                  disabled={props.disabled}
                  aria-invalid={Boolean(errors[index])}
                  onChange={(event) => {
                    const pattern = event.target.value
                    setRows(
                      rows.map((item) =>
                        item.id === row.id ? { ...item, pattern } : item
                      )
                    )
                  }}
                />
                <Select
                  items={options}
                  value={row.endpoint}
                  disabled={props.disabled}
                  onValueChange={(value) => {
                    const endpoint = endpoints.find((item) => item === value)
                    if (endpoint) {
                      setRows(
                        rows.map((item) =>
                          item.id === row.id ? { ...item, endpoint } : item
                        )
                      )
                    }
                  }}
                >
                  <SelectTrigger
                    aria-label={t('Target endpoint')}
                    className='w-full min-w-0'
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent alignItemWithTrigger={false}>
                    <SelectGroup>
                      {options.map((option) => (
                        <SelectItem key={option.value} value={option.value}>
                          {option.label}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <Button
                  type='button'
                  variant='ghost'
                  disabled={props.disabled}
                  onClick={() =>
                    setRows(rows.filter((item) => item.id !== row.id))
                  }
                >
                  {t('Delete rule')}
                </Button>
              </div>
              {errors[index] && (
                <p role='alert' className='text-destructive text-sm'>
                  {errors[index]}
                </p>
              )}
            </div>
          ))}
        </section>
        {geminiReachable && (
          <div className='grid gap-2'>
            <Label htmlFor='gemini-upstream-auth'>
              {t('Gemini endpoint authentication')}
            </Label>
            <Select
              items={GEMINI_UPSTREAM_AUTH_OPTIONS.map((option) => ({
                value: option.value,
                label: t(option.label),
              }))}
              value={authValue}
              disabled={props.disabled}
              onValueChange={(value) => {
                setAuth(value === 'bearer' ? 'bearer' : '')
              }}
            >
              <SelectTrigger id='gemini-upstream-auth' className='w-full'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent alignItemWithTrigger={false}>
                <SelectGroup>
                  {GEMINI_UPSTREAM_AUTH_OPTIONS.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      {t(option.label)}
                    </SelectItem>
                  ))}
                </SelectGroup>
              </SelectContent>
            </Select>
          </div>
        )}
      </div>
    </Dialog>
  )
}
