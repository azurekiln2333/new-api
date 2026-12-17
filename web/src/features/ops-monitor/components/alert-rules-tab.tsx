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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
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
import { Switch } from '@/components/ui/switch'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import {
  createOpsAlertRule,
  deleteOpsAlertRule,
  evaluateOpsAlertRules,
  listOpsAlertRules,
  setOpsAlertRuleEnabled,
  updateOpsAlertRule,
  type OpsAlertRule,
  type OpsAlertRuleInput,
} from '../api'

const RULE_KINDS = [
  'error_rate',
  'p95_latency',
  'cpu_pressure',
  'channel_unavailable',
] as const

const RULE_KIND_KEYS: Record<string, string> = {
  error_rate: 'Error rate',
  p95_latency: 'P95 latency',
  cpu_pressure: 'CPU pressure',
  channel_unavailable: 'Channel unavailable',
}

function ruleKindLabel(rule: OpsAlertRule, t: (key: string) => string) {
  const key = RULE_KIND_KEYS[rule.kind]
  return key ? t(key) : rule.kind
}

const EMPTY_FORM: OpsAlertRuleInput = {
  name: '',
  kind: 'error_rate',
  threshold: 5,
  window_seconds: 300,
  cooldown_seconds: 600,
  channel_id: 0,
  notify_channel: 'webhook',
  notify_target: '',
  notify_secret: '',
  enabled: true,
}

/**
 * Alert rules CRUD. Rules are edited through one inline form; secrets are
 * write-only and the list only shows whether a secret exists.
 */
export function AlertRulesTab() {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const [form, setForm] = useState<OpsAlertRuleInput>(EMPTY_FORM)
  const [editingId, setEditingId] = useState<number | null>(null)
  const [clearSecret, setClearSecret] = useState(false)
  const [deleteTarget, setDeleteTarget] = useState<OpsAlertRule | null>(null)

  const rulesQuery = useQuery({
    queryKey: ['ops-alert-rules'],
    queryFn: listOpsAlertRules,
    retry: false,
  })

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ['ops-alert-rules'] })
  }

  const saveMutation = useMutation({
    mutationFn: async () => {
      const payload: OpsAlertRuleInput = {
        ...form,
        clear_secret: editingId != null && clearSecret ? true : undefined,
      }
      if (editingId != null) {
        return updateOpsAlertRule(editingId, payload)
      }
      return createOpsAlertRule(payload)
    },
    onSuccess: () => {
      toast.success(
        editingId != null ? t('Alert rule updated') : t('Alert rule created')
      )
      setForm(EMPTY_FORM)
      setEditingId(null)
      setClearSecret(false)
      invalidate()
    },
    onError: () => toast.error(t('Failed to save the alert rule')),
  })

  const toggleMutation = useMutation({
    mutationFn: (input: { id: number; enabled: boolean }) =>
      setOpsAlertRuleEnabled(input.id, input.enabled),
    onSuccess: invalidate,
    onError: () => toast.error(t('Failed to update the alert rule')),
  })

  const evaluateMutation = useMutation({
    mutationFn: evaluateOpsAlertRules,
    onSuccess: (result) => {
      toast.success(
        t('Evaluation finished: {{count}} triggered', { count: result.fired })
      )
      invalidate()
      void queryClient.invalidateQueries({ queryKey: ['ops-alert-events'] })
    },
    onError: () => toast.error(t('Failed to run alert evaluation')),
  })

  const deleteMutation = useMutation({
    mutationFn: (id: number) => deleteOpsAlertRule(id),
    onSuccess: () => {
      toast.success(t('Alert rule deleted'))
      setDeleteTarget(null)
      invalidate()
    },
    onError: () => toast.error(t('Failed to delete the alert rule')),
  })

  const startEdit = (rule: OpsAlertRule) => {
    setEditingId(rule.id)
    setClearSecret(false)
    setForm({
      name: rule.name,
      kind: rule.kind,
      threshold: rule.threshold,
      window_seconds: rule.window_seconds,
      cooldown_seconds: rule.cooldown_seconds,
      channel_id: rule.channel_id,
      notify_channel: rule.notify_channel,
      notify_target: '',
      notify_secret: '',
      enabled: rule.enabled,
      revision: rule.revision,
    })
  }

  const cancelEdit = () => {
    setEditingId(null)
    setClearSecret(false)
    setForm(EMPTY_FORM)
  }

  const rules = rulesQuery.data ?? []

  return (
    <div className='space-y-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <h3 className='text-sm font-semibold'>{t('Alert rules')}</h3>
        <div className='flex flex-wrap items-center gap-2'>
          <Button
            variant='outline'
            size='sm'
            disabled={evaluateMutation.isPending}
            onClick={() => evaluateMutation.mutate()}
          >
            <RefreshCw className='size-3.5' />
            {t('Evaluate now')}
          </Button>
        </div>
      </div>

      <Card>
        <CardContent className='space-y-3'>
          <div className='grid gap-3 md:grid-cols-2'>
            <div className='space-y-1'>
              <Label htmlFor='ops-rule-name'>{t('Name')}</Label>
              <Input
                id='ops-rule-name'
                value={form.name}
                maxLength={128}
                onChange={(event) =>
                  setForm((previous) => ({
                    ...previous,
                    name: event.target.value,
                  }))
                }
              />
            </div>
            <div className='space-y-1'>
              <Label>{t('Kind')}</Label>
              <Select
                value={form.kind}
                onValueChange={(value) => {
                  if (value) {
                    setForm((previous) => ({ ...previous, kind: value }))
                  }
                }}
              >
                <SelectTrigger aria-label={t('Kind')} className='w-full'>
                  <SelectValue>
                    {t(RULE_KIND_KEYS[form.kind] ?? form.kind)}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    {RULE_KINDS.map((kind) => (
                      <SelectItem
                        key={kind}
                        value={kind}
                        className='[&_[data-slot=select-item-text]]:items-center'
                      >
                        {t(RULE_KIND_KEYS[kind])}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
            </div>
            <div className='space-y-1'>
              <Label htmlFor='ops-rule-threshold'>{t('Threshold')}</Label>
              <Input
                id='ops-rule-threshold'
                type='number'
                value={form.threshold}
                onChange={(event) =>
                  setForm((previous) => ({
                    ...previous,
                    threshold: Number(event.target.value),
                  }))
                }
              />
            </div>
            <div className='space-y-1'>
              <Label htmlFor='ops-rule-window'>{t('Window (seconds)')}</Label>
              <Input
                id='ops-rule-window'
                type='number'
                min={60}
                max={86400}
                value={form.window_seconds}
                onChange={(event) =>
                  setForm((previous) => ({
                    ...previous,
                    window_seconds: Number(event.target.value),
                  }))
                }
              />
            </div>
            <div className='space-y-1'>
              <Label htmlFor='ops-rule-cooldown'>
                {t('Cooldown (seconds)')}
              </Label>
              <Input
                id='ops-rule-cooldown'
                type='number'
                min={0}
                value={form.cooldown_seconds}
                onChange={(event) =>
                  setForm((previous) => ({
                    ...previous,
                    cooldown_seconds: Number(event.target.value),
                  }))
                }
              />
            </div>
            {form.kind === 'channel_unavailable' && (
              <div className='space-y-1'>
                <Label htmlFor='ops-rule-channel'>{t('Channel ID')}</Label>
                <Input
                  id='ops-rule-channel'
                  type='number'
                  min={0}
                  value={form.channel_id}
                  onChange={(event) =>
                    setForm((previous) => ({
                      ...previous,
                      channel_id: Number(event.target.value),
                    }))
                  }
                />
              </div>
            )}
            <div className='space-y-1'>
              <Label>{t('Notification channel')}</Label>
              <Select
                value={form.notify_channel}
                onValueChange={(value) => {
                  if (value) {
                    setForm((previous) => ({
                      ...previous,
                      notify_channel: value,
                    }))
                  }
                }}
              >
                <SelectTrigger
                  aria-label={t('Notification channel')}
                  className='w-full'
                >
                  <SelectValue>
                    {form.notify_channel === 'email'
                      ? t('Email')
                      : t('Webhook')}
                  </SelectValue>
                </SelectTrigger>
                <SelectContent alignItemWithTrigger={false}>
                  <SelectGroup>
                    <SelectItem value='webhook'>{t('Webhook')}</SelectItem>
                    <SelectItem value='email'>{t('Email')}</SelectItem>
                  </SelectGroup>
                </SelectContent>
              </Select>
            </div>
            <div className='space-y-1'>
              <Label htmlFor='ops-rule-target'>
                {form.notify_channel === 'email'
                  ? t('Recipient email')
                  : t('Webhook URL')}
              </Label>
              <Input
                id='ops-rule-target'
                value={form.notify_target}
                placeholder={
                  editingId != null ? t('Leave empty to keep current') : ''
                }
                onChange={(event) =>
                  setForm((previous) => ({
                    ...previous,
                    notify_target: event.target.value,
                  }))
                }
              />
            </div>
            <div className='space-y-1'>
              <Label htmlFor='ops-rule-secret'>
                {t('Webhook signing secret')}
              </Label>
              <Input
                id='ops-rule-secret'
                type='password'
                autoComplete='new-password'
                value={form.notify_secret ?? ''}
                placeholder={
                  editingId != null ? t('Leave empty to keep current') : ''
                }
                onChange={(event) =>
                  setForm((previous) => ({
                    ...previous,
                    notify_secret: event.target.value,
                  }))
                }
              />
            </div>
          </div>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <label className='flex items-center gap-2 text-sm'>
              <Switch
                checked={form.enabled}
                onCheckedChange={(checked) =>
                  setForm((previous) => ({ ...previous, enabled: checked }))
                }
              />
              {t('Enabled')}
            </label>
            <div className='flex items-center gap-2'>
              {editingId != null && (
                <Button variant='ghost' size='sm' onClick={cancelEdit}>
                  {t('Cancel')}
                </Button>
              )}
              <Button
                size='sm'
                disabled={saveMutation.isPending}
                onClick={() => saveMutation.mutate()}
              >
                <Plus className='size-3.5' />
                {editingId != null ? t('Save rule') : t('Create rule')}
              </Button>
            </div>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardContent>
          {rulesQuery.isPending && (
            <p className='text-muted-foreground text-sm'>{t('Loading...')}</p>
          )}
          {!rulesQuery.isPending && rules.length === 0 && (
            <p className='text-muted-foreground text-sm'>
              {t('No alert rules yet')}
            </p>
          )}
          {!rulesQuery.isPending && rules.length > 0 && (
            <ul className='space-y-2'>
              {rules.map((rule) => (
                <li
                  key={rule.id}
                  className='flex flex-wrap items-center justify-between gap-2 border-b pb-2 last:border-b-0'
                >
                  <div className='min-w-0 space-y-0.5'>
                    <div className='flex flex-wrap items-center gap-2 text-sm font-medium'>
                      {rule.name}
                      <StatusBadge
                        label={ruleKindLabel(rule, t)}
                        variant='neutral'
                        copyable={false}
                      />
                      {rule.status === 'firing' && (
                        <StatusBadge
                          label={t('Firing')}
                          variant='danger'
                          copyable={false}
                        />
                      )}
                    </div>
                    <div className='text-muted-foreground text-xs'>
                      {t('Threshold {{threshold}} · window {{window}}s', {
                        threshold: formatNumber(rule.threshold, locale),
                        window: rule.window_seconds,
                      })}
                      {rule.last_observed_detail
                        ? ` · ${rule.last_observed_detail}`
                        : ''}
                      {rule.has_secret ? ` · ${t('Secret configured')}` : ''}
                    </div>
                  </div>
                  <div className='flex items-center gap-2'>
                    <Switch
                      aria-label={t('Enabled')}
                      checked={rule.enabled}
                      onCheckedChange={(checked) =>
                        toggleMutation.mutate({ id: rule.id, enabled: checked })
                      }
                    />
                    <Button
                      variant='outline'
                      size='sm'
                      onClick={() => startEdit(rule)}
                    >
                      {t('Edit')}
                    </Button>
                    <Button
                      variant='destructive'
                      size='sm'
                      onClick={() => setDeleteTarget(rule)}
                    >
                      {t('Delete')}
                    </Button>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </CardContent>
      </Card>

      <ConfirmDialog
        open={deleteTarget != null}
        onOpenChange={(open) => {
          if (!open) setDeleteTarget(null)
        }}
        title={t('Delete alert rule')}
        desc={t(
          'Deleting the rule stops future alerts; recorded alert events stay in history.'
        )}
        confirmText={t('Delete')}
        destructive
        isLoading={deleteMutation.isPending}
        handleConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id)
        }}
      />
    </div>
  )
}
