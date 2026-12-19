import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsCard } from '../components/settings-card'
import { SettingsSection } from '../components/settings-section'
import { getPolicyConfig, type UpstreamErrorCustomRule } from './api'
import { useSavePolicy } from './use-save-policy'

const EMPTY_RULE: UpstreamErrorCustomRule = {
  id: '',
  name: '',
  enabled: true,
  match_status_codes: '',
  match_type: 'contains',
  match_pattern: '',
  channel_ids: [],
  response_status: 400,
  response_code: 'upstream_custom_error',
  response_message: '',
  skip_retry: false,
  skip_auto_disable: false,
}

const ROUND_LIMIT_RULE: UpstreamErrorCustomRule = {
  id: 'turn-limit',
  name: 'Turn limit',
  enabled: true,
  match_status_codes: '400',
  match_type: 'contains',
  match_pattern: 'reached 100 model turns',
  channel_ids: [],
  response_status: 429,
  response_code: 'conversation_turn_limit',
  response_message:
    'This conversation reached the turn limit. Start a new chat or compact the context to continue.',
  skip_retry: true,
  skip_auto_disable: true,
}

function normalizeRule(rule: UpstreamErrorCustomRule): UpstreamErrorCustomRule {
  return {
    ...rule,
    id: rule.id.trim() || `rule-${Date.now()}`,
    name: rule.name.trim(),
    match_pattern: rule.match_pattern.trim(),
    match_status_codes: rule.match_status_codes.trim(),
    response_code: rule.response_code.trim() || 'upstream_custom_error',
  }
}

export function CustomRulesSection() {
  const { t } = useTranslation()
  const role = useAuthStore((state) => state.auth.user?.role)
  const canEdit = role === ROLE.SUPER_ADMIN
  const save = useSavePolicy()
  const query = useQuery({
    queryKey: ['request-policy'],
    queryFn: ({ signal }) => getPolicyConfig({ signal }),
    staleTime: 0,
  })
  const [dialogOpen, setDialogOpen] = useState(false)
  const [draft, setDraft] = useState<UpstreamErrorCustomRule>(EMPTY_RULE)
  const [channelInput, setChannelInput] = useState('')
  const [editingIndex, setEditingIndex] = useState<number | null>(null)

  if (query.isLoading) return <LoadingState />
  if (query.isError || !query.data) {
    return <ErrorState title={t('Failed to load request policy settings')} />
  }
  const rules = query.data.upstream_error_custom_rules ?? []
  const saving = save.isPending

  const persist = (next: UpstreamErrorCustomRule[]) => {
    save.mutate({ UpstreamErrorCustomRules: JSON.stringify(next) })
  }

  const openAdd = () => {
    setDraft({ ...EMPTY_RULE })
    setChannelInput('')
    setEditingIndex(null)
    setDialogOpen(true)
  }

  const openEdit = (index: number) => {
    setDraft({ ...rules[index] })
    setChannelInput(rules[index].channel_ids.join(', '))
    setEditingIndex(index)
    setDialogOpen(true)
  }

  const submitDraft = () => {
    if (!draft.name.trim() || !draft.match_pattern.trim()) {
      toast.error(t('Name and match pattern are required'))
      return
    }
    const channelIds = channelInput
      .split(/[,\s]+/)
      .map((value) => Number(value))
      .filter((value) => Number.isInteger(value) && value > 0)
    const normalized = normalizeRule({ ...draft, channel_ids: channelIds })
    const next = [...rules]
    if (editingIndex === null) next.push(normalized)
    else next[editingIndex] = normalized
    persist(next)
    setDialogOpen(false)
  }

  const removeRule = (index: number) => {
    persist(rules.filter((_, i) => i !== index))
  }

  const toggleRule = (index: number, enabled: boolean) => {
    persist(rules.map((rule, i) => (i === index ? { ...rule, enabled } : rule)))
  }

  const fillPreset = () => {
    persist([...rules, { ...ROUND_LIMIT_RULE, id: `turn-limit-${Date.now()}` }])
  }

  return (
    <SettingsSection title={t('Custom upstream error rules')}>
      <div className='text-muted-foreground space-y-2 text-sm'>
        <p>
          {t(
            'When an upstream error matches a rule, the gateway returns the configured status, code and message. The first enabled matching rule wins.'
          )}
        </p>
      </div>
      <SettingsCard title={t('Rules')} className='shadow-none'>
        <div className='space-y-3'>
          {canEdit && (
            <div className='flex flex-wrap gap-2'>
              <Button type='button' onClick={openAdd} disabled={saving}>
                {t('Add rule')}
              </Button>
              <Button
                type='button'
                variant='outline'
                onClick={fillPreset}
                disabled={saving}
              >
                {t('Fill 100-round preset')}
              </Button>
            </div>
          )}
          {rules.length === 0 ? (
            <p className='text-muted-foreground text-sm'>
              {t('No custom rules yet.')}
            </p>
          ) : (
            <ul className='space-y-3'>
              {rules.map((rule, index) => (
                <li
                  key={
                    rule.id ||
                    `${rule.match_type}-${rule.match_pattern}-${rule.response_code}`
                  }
                  className='flex flex-wrap items-center justify-between gap-2 rounded-md border p-3'
                >
                  <div className='min-w-0 space-y-1'>
                    <div className='flex items-center gap-2'>
                      <span className='font-medium'>
                        {rule.name || rule.id}
                      </span>
                      <Badge variant={rule.enabled ? 'default' : 'secondary'}>
                        {rule.enabled ? t('Enabled') : t('Disabled')}
                      </Badge>
                      <Badge variant='outline'>
                        {rule.match_type === 'regex'
                          ? t('Regular expression')
                          : t('Contains')}
                      </Badge>
                    </div>
                    <p className='text-muted-foreground truncate text-xs'>
                      {rule.match_status_codes
                        ? `${rule.match_status_codes} · `
                        : ''}
                      {rule.match_pattern} → {rule.response_status}{' '}
                      {rule.response_code}
                    </p>
                  </div>
                  <div className='flex items-center gap-2'>
                    <Switch
                      checked={rule.enabled}
                      disabled={!canEdit || saving}
                      aria-label={
                        rule.enabled ? t('Disable rule') : t('Enable rule')
                      }
                      onCheckedChange={(checked) => toggleRule(index, checked)}
                    />
                    <Button
                      type='button'
                      size='sm'
                      variant='outline'
                      disabled={!canEdit || saving}
                      onClick={() => openEdit(index)}
                    >
                      {t('Edit')}
                    </Button>
                    <Button
                      type='button'
                      size='sm'
                      variant='destructive'
                      disabled={!canEdit || saving}
                      onClick={() => removeRule(index)}
                    >
                      {t('Delete')}
                    </Button>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </div>
      </SettingsCard>
      <Dialog
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        title={editingIndex === null ? t('Add rule') : t('Edit rule')}
        footer={
          <div className='flex justify-end gap-2'>
            <Button
              type='button'
              variant='outline'
              onClick={() => setDialogOpen(false)}
            >
              {t('Cancel')}
            </Button>
            <Button type='button' disabled={saving} onClick={submitDraft}>
              {t('Save Changes')}
            </Button>
          </div>
        }
      >
        <div className='grid gap-4 sm:grid-cols-2'>
          <Field>
            <FieldLabel htmlFor='custom-rule-name'>{t('Name')}</FieldLabel>
            <Input
              id='custom-rule-name'
              value={draft.name}
              onChange={(event) =>
                setDraft({ ...draft, name: event.target.value })
              }
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='custom-rule-match-type'>
              {t('Match type')}
            </FieldLabel>
            <Select
              value={draft.match_type}
              onValueChange={(value) =>
                setDraft({
                  ...draft,
                  match_type: value === 'regex' ? 'regex' : 'contains',
                })
              }
            >
              <SelectTrigger id='custom-rule-match-type'>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value='contains'>{t('Contains')}</SelectItem>
                <SelectItem value='regex'>{t('Regular expression')}</SelectItem>
              </SelectContent>
            </Select>
          </Field>
          <Field className='sm:col-span-2'>
            <FieldLabel htmlFor='custom-rule-pattern'>
              {t('Match pattern')}
            </FieldLabel>
            <Input
              id='custom-rule-pattern'
              value={draft.match_pattern}
              onChange={(event) =>
                setDraft({ ...draft, match_pattern: event.target.value })
              }
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='custom-rule-status-codes'>
              {t('Upstream status codes')}
            </FieldLabel>
            <Input
              id='custom-rule-status-codes'
              placeholder='400,500-599'
              value={draft.match_status_codes}
              onChange={(event) =>
                setDraft({ ...draft, match_status_codes: event.target.value })
              }
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='custom-rule-channel-ids'>
              {t('Channel IDs')}
            </FieldLabel>
            <Input
              id='custom-rule-channel-ids'
              placeholder='89, 90'
              value={channelInput}
              onChange={(event) => setChannelInput(event.target.value)}
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='custom-rule-response-status'>
              {t('Response status')}
            </FieldLabel>
            <Input
              id='custom-rule-response-status'
              type='number'
              value={draft.response_status}
              onChange={(event) =>
                setDraft({
                  ...draft,
                  response_status: Number(event.target.value) || 400,
                })
              }
            />
          </Field>
          <Field>
            <FieldLabel htmlFor='custom-rule-response-code'>
              {t('Response code')}
            </FieldLabel>
            <Input
              id='custom-rule-response-code'
              value={draft.response_code}
              onChange={(event) =>
                setDraft({ ...draft, response_code: event.target.value })
              }
            />
          </Field>
          <Field className='sm:col-span-2'>
            <FieldLabel htmlFor='custom-rule-response-message'>
              {t('Response message')}
            </FieldLabel>
            <Textarea
              id='custom-rule-response-message'
              value={draft.response_message}
              onChange={(event) =>
                setDraft({ ...draft, response_message: event.target.value })
              }
            />
          </Field>
          <label className='flex items-center gap-2 text-sm'>
            <Switch
              checked={draft.skip_retry}
              onCheckedChange={(checked) =>
                setDraft({ ...draft, skip_retry: checked })
              }
            />
            {t('Do not retry this error')}
          </label>
          <label className='flex items-center gap-2 text-sm'>
            <Switch
              checked={draft.skip_auto_disable}
              onCheckedChange={(checked) =>
                setDraft({ ...draft, skip_auto_disable: checked })
              }
            />
            {t('Do not auto-disable the channel')}
          </label>
        </div>
      </Dialog>
    </SettingsSection>
  )
}
