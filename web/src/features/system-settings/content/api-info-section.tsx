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
import { zodResolver } from '@hookform/resolvers/zod'
import { useQuery } from '@tanstack/react-query'
import {
  Eye,
  EyeOff,
  Plus,
  Trash2,
  Save,
  ChevronUp,
  ChevronDown,
} from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import * as z from 'zod'

import { BadgeCell } from '@/components/data-table/core/badge-cell'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { StaticRowActions } from '@/components/data-table/static/static-row-actions'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { listSystemInstances } from '@/features/system-info/api'
import { getBgColorClass } from '@/lib/colors'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { createServerError } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsSwitchField } from '../components/settings-form-layout'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOption } from '../hooks/use-update-option'

type ApiInfo = {
  id: number
  url: string
  route: string
  description: string
  color: string
  /** System instance this API domain is bound to. Empty means unbound. */
  node_name?: string
  hidden?: boolean
}

type ApiInfoSectionProps = {
  enabled: boolean
  data: string
}

const createApiInfoSchema = (t: (key: string) => string) =>
  z.object({
    url: z.string().url(t('Must be a valid URL')),
    route: z.string().min(1, t('Route is required')),
    description: z.string().min(1, t('Description is required')),
    color: z.string().min(1, t('Color is required')),
    node_name: z.string().optional(),
    hidden: z.boolean(),
  })

type ApiInfoFormValues = z.infer<ReturnType<typeof createApiInfoSchema>>

const API_INFO_FORM_ID = 'api-info-form'

const colorOptions = [
  { value: 'blue', label: 'Blue' },
  { value: 'green', label: 'Green' },
  { value: 'cyan', label: 'Cyan' },
  { value: 'purple', label: 'Purple' },
  { value: 'pink', label: 'Pink' },
  { value: 'red', label: 'Red' },
  { value: 'orange', label: 'Orange' },
  { value: 'amber', label: 'Amber' },
  { value: 'yellow', label: 'Yellow' },
  { value: 'lime', label: 'Lime' },
  { value: 'teal', label: 'Teal' },
  { value: 'indigo', label: 'Indigo' },
  { value: 'violet', label: 'Violet' },
  { value: 'slate', label: 'Slate' },
]

function nextApiInfoId(reserved: Set<number>, highWater: number) {
  let id = highWater < Number.MAX_SAFE_INTEGER ? highWater + 1 : 1
  while (reserved.has(id)) {
    id = id < Number.MAX_SAFE_INTEGER ? id + 1 : 1
  }
  return id
}

function parseApiInfoList(data: string): ApiInfo[] {
  try {
    const parsed = JSON.parse(data || '[]')
    if (!Array.isArray(parsed)) return []

    // Reserve even later rows before assigning legacy IDs after wraparound.
    const reserved = new Set<number>()
    let highWater = 0
    for (const item of parsed) {
      if (Number.isSafeInteger(item.id) && item.id > 0) {
        reserved.add(item.id)
        highWater = Math.max(highWater, item.id)
      }
    }
    const seen = new Set<number>()
    return parsed.map((item) => {
      if (reserved.has(item.id) && !seen.has(item.id)) {
        seen.add(item.id)
        return item
      }
      highWater = nextApiInfoId(reserved, highWater)
      reserved.add(highWater)
      return { ...item, id: highWater }
    })
  } catch {
    return []
  }
}

export function ApiInfoSection({ enabled, data }: ApiInfoSectionProps) {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const canReadInstances = user?.role === ROLE.SUPER_ADMIN
  const updateOption = useUpdateOption()
  const apiInfoSchema = createApiInfoSchema(t)
  const parsedApiInfoList = useMemo(() => parseApiInfoList(data), [data])
  const visibilitySavePending = useRef(false)
  const allocatedIds = useRef(new Set<number>())
  const [draftApiInfoList, setDraftApiInfoList] = useState<ApiInfo[] | null>(
    null
  )
  const [isEnabledDraft, setIsEnabledDraft] = useState<boolean | null>(null)
  const [selectedIds, setSelectedIds] = useState<number[]>([])
  const [showDialog, setShowDialog] = useState(false)
  const [showDeleteDialog, setShowDeleteDialog] = useState(false)
  const [editingApiInfo, setEditingApiInfo] = useState<ApiInfo | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<'single' | 'batch'>('single')
  const apiInfoList = draftApiInfoList ?? parsedApiInfoList
  const isEnabled = isEnabledDraft ?? enabled
  const hasChanges = draftApiInfoList !== null

  useEffect(() => {
    setIsEnabledDraft(null)
  }, [enabled])

  const instancesQuery = useQuery({
    queryKey: [
      'system-info',
      'instances',
      user?.id,
      user?.role,
      canReadInstances,
    ],
    queryFn: async () => {
      const result = await listSystemInstances()
      if (!result.success || !Array.isArray(result.data)) {
        throw createServerError(result, t('We could not load instances.'))
      }
      return result.data.map((instance) => ({
        node_name: instance.node_name,
        status: instance.status,
      }))
    },
    enabled: canReadInstances && showDialog,
    staleTime: 30_000,
    retry: false,
    meta: { errorToast: false },
  })

  const form = useForm<ApiInfoFormValues>({
    resolver: zodResolver(apiInfoSchema),
    defaultValues: {
      url: '',
      route: '',
      description: '',
      color: 'blue',
      node_name: '',
      hidden: false,
    },
  })
  const selectedNodeName =
    useWatch({ control: form.control, name: 'node_name' }) ?? ''
  const instanceOptions = useMemo(() => {
    const options = [{ value: '', label: t('Unbound') }]
    if (canReadInstances) {
      for (const instance of instancesQuery.data ?? []) {
        if (
          !instance.node_name ||
          options.some((option) => option.value === instance.node_name)
        ) {
          continue
        }
        const status = instance.status === 'online' ? t('Online') : t('Stale')
        options.push({
          value: instance.node_name,
          label: `${instance.node_name} (${status})`,
        })
      }
    }
    // A saved or newly chosen binding must survive stale/missing metadata.
    // Never reconcile the form value by clearing it when the list changes.
    for (const nodeName of [editingApiInfo?.node_name, selectedNodeName]) {
      if (nodeName && !options.some((option) => option.value === nodeName)) {
        const status =
          canReadInstances && instancesQuery.isSuccess
            ? t('Unavailable')
            : t('Unknown')
        options.push({ value: nodeName, label: `${nodeName} (${status})` })
      }
    }
    return options
  }, [
    canReadInstances,
    editingApiInfo?.node_name,
    instancesQuery.data,
    instancesQuery.isSuccess,
    selectedNodeName,
    t,
  ])

  const handleToggleEnabled = async (checked: boolean) => {
    try {
      await updateOption.mutateAsync({
        key: 'console_setting.api_info_enabled',
        value: checked,
      })
      setIsEnabledDraft(checked)
      toast.success(t('Setting saved'))
    } catch (error) {
      handleServerError(error, t('Failed to update setting'))
    }
  }

  const handleToggleVisibility = async (apiInfo: ApiInfo) => {
    if (visibilitySavePending.current || updateOption.isPending) return
    if (!parsedApiInfoList.some((entry) => entry.id === apiInfo.id)) return

    const hidden = !apiInfo.hidden
    // Only visibility is an immediate save. Unsubmitted edits, new rows,
    // deletions and display ordering remain in the existing explicit draft.
    const submitted = parsedApiInfoList.map((entry) =>
      entry.id === apiInfo.id ? { ...entry, hidden } : entry
    )
    visibilitySavePending.current = true
    try {
      await updateOption.mutateAsync({
        key: 'console_setting.api_info',
        value: JSON.stringify(submitted),
      })
      setDraftApiInfoList(
        (current) =>
          current?.map((entry) =>
            entry.id === apiInfo.id ? { ...entry, hidden } : entry
          ) ?? null
      )
    } catch (error) {
      handleServerError(error, t('Failed to save API info'))
    } finally {
      visibilitySavePending.current = false
    }
  }

  const handleAdd = () => {
    setEditingApiInfo(null)
    form.reset({
      url: '',
      route: '',
      description: '',
      color: 'blue',
      node_name: '',
      hidden: false,
    })
    setShowDialog(true)
  }

  const handleEdit = (apiInfo: ApiInfo) => {
    setEditingApiInfo(apiInfo)
    form.reset({
      url: apiInfo.url,
      route: apiInfo.route,
      description: apiInfo.description,
      color: apiInfo.color,
      node_name: apiInfo.node_name ?? '',
      hidden: apiInfo.hidden ?? false,
    })
    setShowDialog(true)
  }

  // One instance may serve many domains, so reordering the entries is purely a
  // display preference; ids stay attached to their entries.
  const handleMove = (id: number, direction: -1 | 1) => {
    const from = apiInfoList.findIndex((item) => item.id === id)
    const to = from + direction
    if (from < 0 || to < 0 || to >= apiInfoList.length) return
    const next = [...apiInfoList]
    const [moved] = next.splice(from, 1)
    next.splice(to, 0, moved)
    setDraftApiInfoList(next)
  }

  const handleDelete = (apiInfo: ApiInfo) => {
    setEditingApiInfo(apiInfo)
    setDeleteTarget('single')
    setShowDeleteDialog(true)
  }

  const handleBatchDelete = () => {
    if (selectedIds.length === 0) {
      toast.error(t('Please select items to delete'))
      return
    }
    setDeleteTarget('batch')
    setShowDeleteDialog(true)
  }

  const confirmDelete = () => {
    if (deleteTarget === 'single' && editingApiInfo) {
      setDraftApiInfoList(
        apiInfoList.filter((item) => item.id !== editingApiInfo.id)
      )
      toast.success(t('API info deleted. Click "Save Settings" to apply.'))
    } else if (deleteTarget === 'batch') {
      setDraftApiInfoList(
        apiInfoList.filter((item) => !selectedIds.includes(item.id))
      )
      setSelectedIds([])
      toast.success(
        t('{{count}} API entries deleted. Click "Save Settings" to apply.', {
          count: selectedIds.length,
        })
      )
    }
    setShowDeleteDialog(false)
    setEditingApiInfo(null)
  }

  const handleSubmitForm = (values: ApiInfoFormValues) => {
    // Normalise the optional binding so an empty field is stored as absent.
    const next: ApiInfoFormValues = {
      ...values,
      node_name: values.node_name?.trim() ? values.node_name.trim() : undefined,
    }
    if (editingApiInfo) {
      setDraftApiInfoList(
        apiInfoList.map((item) =>
          item.id === editingApiInfo.id ? { ...item, ...next } : item
        )
      )
      toast.success(t('API info updated. Click "Save Settings" to apply.'))
    } else {
      // A pending save can still persist a row removed from the draft.
      const reserved = new Set([
        ...allocatedIds.current,
        ...parsedApiInfoList.map((item) => item.id),
        ...apiInfoList.map((item) => item.id),
      ])
      const newId = nextApiInfoId(reserved, Math.max(0, ...reserved))
      allocatedIds.current.add(newId)
      setDraftApiInfoList([...apiInfoList, { id: newId, ...next }])
      toast.success(t('API info added. Click "Save Settings" to apply.'))
    }
    setShowDialog(false)
  }

  const handleSaveAll = async () => {
    if (visibilitySavePending.current || updateOption.isPending) return
    const submitted = apiInfoList
    try {
      // parseApiInfoList already gives every row a distinct positive id, so the
      // list is persisted as-is and legacy rows stop depending on array
      // position from this save on.
      const result = await updateOption.mutateAsync({
        key: 'console_setting.api_info',
        value: JSON.stringify(submitted),
      })
      if (result.success) {
        setDraftApiInfoList((current) =>
          current === submitted ? null : current
        )
      }
    } catch (error) {
      handleServerError(error, t('Failed to save API info'))
    }
  }

  const toggleSelectAll = (checked: boolean) => {
    setSelectedIds(checked ? apiInfoList.map((item) => item.id) : [])
  }

  const toggleSelectOne = (id: number, checked: boolean) => {
    setSelectedIds((prev) =>
      checked ? [...prev, id] : prev.filter((item) => item !== id)
    )
  }

  const getColorClass = (color: string) => getBgColorClass(color)

  return (
    <SettingsSection title={t('API Addresses')}>
      <div className='space-y-4'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <div className='flex flex-wrap items-center gap-2'>
            <Button onClick={handleAdd} size='sm'>
              <Plus className='mr-2 h-4 w-4' />
              {t('Add API')}
            </Button>
            <Button
              onClick={handleBatchDelete}
              size='sm'
              variant='destructive'
              disabled={selectedIds.length === 0}
            >
              <Trash2 className='mr-2 h-4 w-4' />
              {t('Delete (')}
              {selectedIds.length})
            </Button>
            <Button
              onClick={handleSaveAll}
              size='sm'
              variant='secondary'
              disabled={!hasChanges || updateOption.isPending}
            >
              <Save className='mr-2 h-4 w-4' />
              {updateOption.isPending ? t('Saving...') : t('Save Settings')}
            </Button>
          </div>
          <SettingsSwitchField
            controlId={`${API_INFO_FORM_ID}-enabled`}
            checked={isEnabled}
            onCheckedChange={handleToggleEnabled}
            disabled={updateOption.isPending}
            label={t('Enabled')}
            className='py-0'
          />
        </div>

        <StaticDataTable
          data={apiInfoList}
          getRowKey={(apiInfo) => apiInfo.id}
          emptyContent={t('No API Domains yet. Click "Add API" to create one.')}
          columns={[
            {
              id: 'select',
              header: (
                <Checkbox
                  checked={
                    selectedIds.length === apiInfoList.length &&
                    apiInfoList.length > 0
                  }
                  onCheckedChange={toggleSelectAll}
                />
              ),
              className: 'w-12',
              cell: (apiInfo) => (
                <Checkbox
                  checked={selectedIds.includes(apiInfo.id)}
                  onCheckedChange={(checked) =>
                    toggleSelectOne(apiInfo.id, checked as boolean)
                  }
                />
              ),
            },
            {
              id: 'url',
              header: t('URL'),
              cellClassName: 'max-w-xs truncate font-mono text-sm',
              cell: (apiInfo) => (
                <BadgeCell>
                  <StatusBadge
                    label={apiInfo.url}
                    variant='neutral'
                    copyable={false}
                  />
                  {apiInfo.hidden && (
                    <StatusBadge
                      label={t('Hidden')}
                      variant='warning'
                      className='shrink-0'
                      copyable={false}
                    />
                  )}
                </BadgeCell>
              ),
            },
            {
              id: 'route',
              header: t('Route'),
              cell: (apiInfo) => (
                <BadgeCell>
                  <StatusBadge
                    label={apiInfo.route}
                    variant='neutral'
                    copyable={false}
                  />
                </BadgeCell>
              ),
            },
            {
              id: 'description',
              header: t('Description'),
              cellClassName: 'max-w-xs truncate',
              cell: (apiInfo) => apiInfo.description,
            },
            {
              id: 'color',
              header: t('Color'),
              cell: (apiInfo) => (
                <div className='flex items-center gap-2'>
                  <div
                    className={`h-4 w-4 rounded-full ${getColorClass(apiInfo.color)}`}
                  />
                  <span className='text-sm capitalize'>{apiInfo.color}</span>
                </div>
              ),
            },
            {
              id: 'node_name',
              header: t('Instance'),
              cellClassName: 'max-w-xs truncate',
              cell: (apiInfo) =>
                apiInfo.node_name ? (
                  <BadgeCell>
                    <StatusBadge
                      label={apiInfo.node_name}
                      variant='neutral'
                      copyable={false}
                    />
                  </BadgeCell>
                ) : (
                  <span className='text-muted-foreground text-sm'>
                    {t('Unbound')}
                  </span>
                ),
            },
            {
              id: 'order',
              header: t('Order'),
              cell: (apiInfo) => (
                <div className='-ml-1.5 flex min-w-0 flex-nowrap items-center gap-1'>
                  <Tooltip>
                    <TooltipTrigger
                      render={
                        <Button
                          type='button'
                          variant='ghost'
                          size='icon-sm'
                          className='shrink-0'
                          aria-label={t('Move up')}
                          disabled={apiInfoList.at(0)?.id === apiInfo.id}
                          onClick={() => handleMove(apiInfo.id, -1)}
                        >
                          <ChevronUp className='size-4' aria-hidden='true' />
                        </Button>
                      }
                    />
                    <TooltipContent>{t('Move up')}</TooltipContent>
                  </Tooltip>
                  <Tooltip>
                    <TooltipTrigger
                      render={
                        <Button
                          type='button'
                          variant='ghost'
                          size='icon-sm'
                          className='shrink-0'
                          aria-label={t('Move down')}
                          disabled={apiInfoList.at(-1)?.id === apiInfo.id}
                          onClick={() => handleMove(apiInfo.id, 1)}
                        >
                          <ChevronDown className='size-4' aria-hidden='true' />
                        </Button>
                      }
                    />
                    <TooltipContent>{t('Move down')}</TooltipContent>
                  </Tooltip>
                </div>
              ),
            },
            {
              id: 'actions',
              header: t('Actions'),
              cell: (apiInfo) => (
                <div className='flex min-w-0 flex-nowrap items-center justify-end gap-1'>
                  <Tooltip>
                    <TooltipTrigger
                      render={
                        <Button
                          type='button'
                          variant='ghost'
                          size='icon-sm'
                          className='shrink-0'
                          aria-label={t(apiInfo.hidden ? 'Show' : 'Hide')}
                          disabled={
                            updateOption.isPending ||
                            !parsedApiInfoList.some(
                              (entry) => entry.id === apiInfo.id
                            )
                          }
                          onClick={() => void handleToggleVisibility(apiInfo)}
                        >
                          {apiInfo.hidden ? (
                            <Eye className='size-4' aria-hidden='true' />
                          ) : (
                            <EyeOff className='size-4' aria-hidden='true' />
                          )}
                        </Button>
                      }
                    />
                    <TooltipContent>
                      {t(apiInfo.hidden ? 'Show' : 'Hide')}
                    </TooltipContent>
                  </Tooltip>
                  <StaticRowActions
                    editLabel={t('Edit')}
                    deleteLabel={t('Delete')}
                    menuLabel={t('Open menu')}
                    onEdit={() => handleEdit(apiInfo)}
                    onDelete={() => handleDelete(apiInfo)}
                    editDisabled={updateOption.isPending}
                    deleteDisabled={updateOption.isPending}
                  />
                </div>
              ),
            },
          ]}
        />
      </div>

      <Dialog
        open={showDialog}
        onOpenChange={setShowDialog}
        title={editingApiInfo ? t('Edit API Shortcut') : t('Add API Shortcut')}
        description={t('Configure API documentation links for the dashboard')}
        contentHeight='auto'
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              onClick={() => setShowDialog(false)}
            >
              {t('Cancel')}
            </Button>
            <Button type='submit' form={API_INFO_FORM_ID}>
              {editingApiInfo ? t('Update') : t('Add')}
            </Button>
          </>
        }
      >
        <Form {...form}>
          <form
            id={API_INFO_FORM_ID}
            onSubmit={form.handleSubmit(handleSubmitForm)}
            className='space-y-4'
          >
            <FormField
              control={form.control}
              name='hidden'
              render={({ field }) => (
                <FormItem>
                  <SettingsSwitchField
                    controlId={`${API_INFO_FORM_ID}-hidden`}
                    label={`${t('Show')} / ${t('Hide')}`}
                    checked={!field.value}
                    onCheckedChange={(show) => field.onChange(!show)}
                  />
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='url'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('API URL')}</FormLabel>
                  <FormControl>
                    <Input
                      placeholder={t('https://api.example.com')}
                      {...field}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='route'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Route Description')}</FormLabel>
                  <FormControl>
                    <Input placeholder={t('e.g., CN2 GIA')} {...field} />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='description'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Description')}</FormLabel>
                  <FormControl>
                    <Input
                      placeholder={t(
                        'e.g., Recommended for China Mainland Users'
                      )}
                      {...field}
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='node_name'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Instance')}</FormLabel>
                  <Select
                    key={`${user?.id}:${user?.role}`}
                    items={instanceOptions}
                    value={field.value ?? ''}
                    onValueChange={(value) => {
                      if (value !== null) field.onChange(value)
                    }}
                    disabled={!canReadInstances}
                  >
                    <FormControl>
                      <SelectTrigger
                        ref={field.ref}
                        onBlur={field.onBlur}
                        className='w-full'
                      >
                        <SelectValue />
                      </SelectTrigger>
                    </FormControl>
                    <SelectContent alignItemWithTrigger={false}>
                      <SelectGroup>
                        {instanceOptions.map((option) => (
                          <SelectItem key={option.value} value={option.value}>
                            {option.label}
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                  {canReadInstances && instancesQuery.isLoading && (
                    <LoadingState inline size='sm' message={t('Loading...')} />
                  )}
                  {canReadInstances && instancesQuery.isError && (
                    <ErrorState
                      className='min-h-0 py-3'
                      title={t('We could not load instances.')}
                      onRetry={() => void instancesQuery.refetch()}
                    />
                  )}
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='color'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Badge Color')}</FormLabel>
                  <Select
                    items={colorOptions.map((option) => ({
                      value: option.value,
                      label: (
                        <div className='flex items-center gap-2'>
                          <div
                            className={`h-4 w-4 rounded-full ${getBgColorClass(option.value)}`}
                          />
                          {option.label}
                        </div>
                      ),
                    }))}
                    onValueChange={field.onChange}
                    value={field.value}
                  >
                    <FormControl>
                      <SelectTrigger>
                        <SelectValue placeholder={t('Select a color')} />
                      </SelectTrigger>
                    </FormControl>
                    <SelectContent alignItemWithTrigger={false}>
                      <SelectGroup>
                        {colorOptions.map((option) => (
                          <SelectItem key={option.value} value={option.value}>
                            <div className='flex items-center gap-2'>
                              <div
                                className={`h-4 w-4 rounded-full ${getBgColorClass(option.value)}`}
                              />
                              {option.label}
                            </div>
                          </SelectItem>
                        ))}
                      </SelectGroup>
                    </SelectContent>
                  </Select>
                  <FormMessage />
                </FormItem>
              )}
            />
          </form>
        </Form>
      </Dialog>

      <AlertDialog open={showDeleteDialog} onOpenChange={setShowDeleteDialog}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('Are you sure?')}</AlertDialogTitle>
            <AlertDialogDescription>
              {deleteTarget === 'single'
                ? t('This API shortcut will be removed from the list.')
                : t('{{count}} API shortcuts will be removed from the list.', {
                    count: selectedIds.length,
                  })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('Cancel')}</AlertDialogCancel>
            <AlertDialogAction variant='destructive' onClick={confirmDelete}>
              {t('Delete')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsSection>
  )
}
