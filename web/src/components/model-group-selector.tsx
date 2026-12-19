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
import { ChevronsUpDown, Check, CpuIcon, LayersIcon } from 'lucide-react'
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
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from '@/components/ui/command'
import {
  Drawer,
  DrawerContent,
  DrawerHeader,
  DrawerTitle,
  DrawerTrigger,
} from '@/components/ui/drawer'
import { Input } from '@/components/ui/input'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { useIsMobile } from '@/hooks/use-mobile'
import { compareModelOptions } from '@/lib/model-options'
import { cn } from '@/lib/utils'

import { formatGroupDetail } from './model-group-selector/group-detail'
import {
  modelGroupSelectorLayoutClasses,
  scrollSelectedOptionIntoView,
} from './model-group-selector/layout'

interface ModelOption {
  label: string
  value: string
  category?: string
  description?: string
}

interface GroupOption {
  label: string
  value: string
  ratio?: number | string
  desc?: string
  description?: string
}

interface ModelSelectorProps {
  selectedModel: string
  models: ModelOption[]
  onModelChange: (value: string) => void
  className?: string
  disabled?: boolean
  /** Associates the trigger with an external `<Label htmlFor>`. */
  triggerId?: string
}

interface GroupSelectorProps {
  selectedGroup: string
  groups: GroupOption[]
  onGroupChange: (value: string) => void
  className?: string
  disabled?: boolean
}

const ModelTriggerButton = React.forwardRef<
  React.ComponentRef<typeof Button>,
  React.ComponentPropsWithoutRef<typeof Button> & {
    currentLabel: string
    triggerClassName?: string
    isDisabled?: boolean
  }
>(({ currentLabel, triggerClassName, isDisabled, ...props }, ref) => (
  <Button
    ref={ref}
    variant='outline'
    role='combobox'
    size='sm'
    className={cn(
      'flex h-8 items-center gap-2 border px-3 font-medium',
      'justify-center p-0 sm:w-auto sm:justify-start sm:px-3',
      'w-8',
      'bg-background text-foreground',
      'hover:bg-accent transition-colors',
      'focus:!ring-0 focus:!outline-none',
      'shadow-none',
      triggerClassName
    )}
    {...props}
    // A trigger wrapper may inject its own props, including a disabled flag, so
    // the caller's intent is applied last and wins.
    disabled={isDisabled}
  >
    <CpuIcon className='text-muted-foreground block size-4 sm:hidden' />
    <span className='text-muted-foreground sm:text-foreground hidden truncate text-xs sm:block'>
      {currentLabel}
    </span>
    <ChevronsUpDown className='text-muted-foreground hidden h-4 w-4 opacity-50 sm:block' />
  </Button>
))

ModelTriggerButton.displayName = 'ModelTriggerButton'

const GroupTriggerButton = React.forwardRef<
  React.ComponentRef<typeof Button>,
  React.ComponentPropsWithoutRef<typeof Button> & {
    currentLabel: string
    triggerClassName?: string
    isDisabled?: boolean
  }
>(({ currentLabel, triggerClassName, isDisabled, ...props }, ref) => (
  <Button
    ref={ref}
    variant='outline'
    role='combobox'
    size='sm'
    className={cn(
      'flex h-8 items-center gap-2 border px-3 font-medium',
      'justify-center p-0 sm:w-auto sm:justify-start sm:px-3',
      'w-8',
      'bg-background text-foreground',
      'hover:bg-accent transition-colors',
      'focus:!ring-0 focus:!outline-none',
      'shadow-none',
      triggerClassName
    )}
    {...props}
    disabled={isDisabled}
  >
    <LayersIcon className='text-muted-foreground block size-4 sm:hidden' />
    <span className='text-muted-foreground sm:text-foreground hidden truncate text-xs sm:block'>
      {currentLabel}
    </span>
    <ChevronsUpDown className='text-muted-foreground hidden h-4 w-4 opacity-50 sm:block' />
  </Button>
))

GroupTriggerButton.displayName = 'GroupTriggerButton'

/**
 * Model Selector Component
 * Styled following Scira's form-component design patterns
 */
export const ModelSelector: React.FC<ModelSelectorProps> = React.memo(
  ({
    selectedModel,
    models,
    onModelChange,
    className,
    disabled = false,
    triggerId,
  }) => {
    const { t } = useTranslation()
    const [open, setOpen] = useState(false)
    const [searchQuery, setSearchQuery] = useState('')
    const isMobile = useIsMobile()

    const currentModel = useMemo(
      () => models.find((m) => m.value === selectedModel),
      [models, selectedModel]
    )

    // Group models by category
    const groupedModels = useMemo(() => {
      const grouped = models.reduce(
        (acc, model) => {
          const category = model.category || t('Other')
          if (!acc[category]) {
            acc[category] = []
          }
          acc[category].push(model)
          return acc
        },
        {} as Record<string, ModelOption[]>
      )
      for (const categoryModels of Object.values(grouped)) {
        categoryModels.sort(compareModelOptions)
      }
      return grouped
    }, [models, t])

    // Filter models by search query
    const filteredModels = useMemo(() => {
      if (!searchQuery.trim()) return groupedModels

      const query = searchQuery.toLowerCase()
      const filtered: Record<string, ModelOption[]> = {}

      Object.entries(groupedModels).forEach(([category, categoryModels]) => {
        const matches = categoryModels.filter(
          (m) =>
            m.label.toLowerCase().includes(query) ||
            m.value.toLowerCase().includes(query) ||
            m.description?.toLowerCase().includes(query)
        )
        if (matches.length > 0) {
          filtered[category] = matches
        }
      })

      return filtered
    }, [groupedModels, searchQuery])

    const handleModelChange = useCallback(
      (value: string) => {
        onModelChange(value)
        setOpen(false)
        setSearchQuery('')
      },
      [onModelChange]
    )

    // Shared command content
    const renderModelCommandContent = () => (
      <Command
        className={cn(
          isMobile
            ? 'h-full flex-1 rounded-lg border-0 bg-transparent'
            : 'rounded-lg'
        )}
        filter={() => 1}
        shouldFilter={false}
      >
        {!isMobile && (
          <CommandInput
            placeholder={t('Search models...')}
            className='h-9'
            value={searchQuery}
            onValueChange={setSearchQuery}
          />
        )}
        <CommandEmpty>{t('No model found.')}</CommandEmpty>
        <CommandList
          className={
            isMobile
              ? 'max-h-[45dvh] flex-1 overflow-y-auto overscroll-contain p-2'
              : 'max-h-[min(60vh,20rem)] overflow-y-auto overscroll-contain'
          }
        >
          {Object.keys(filteredModels).length === 0 ? (
            <div className='text-muted-foreground px-3 py-6 text-xs'>
              {t('No model found.')}
            </div>
          ) : (
            Object.entries(filteredModels).map(
              ([category, categoryModels], categoryIndex) => (
                <CommandGroup key={category}>
                  {categoryIndex > 0 && (
                    <div className='border-border my-1 border-t' />
                  )}
                  <div
                    className={cn(
                      'text-muted-foreground px-2 py-1 font-medium',
                      isMobile ? 'text-xs' : 'text-[10px]'
                    )}
                  >
                    {t('{{category}} Models', { category })}
                  </div>
                  {categoryModels.map((model) => (
                    <CommandItem
                      key={model.value}
                      value={model.value}
                      onSelect={handleModelChange}
                      className={cn(
                        'mb-0.5 flex items-center justify-between rounded-lg px-2 py-1.5 text-xs',
                        'transition-all duration-200',
                        'hover:bg-accent',
                        'data-[selected=true]:bg-accent'
                      )}
                    >
                      <div className='flex min-w-0 flex-1 items-center gap-1'>
                        <div
                          className={cn(
                            'truncate font-medium',
                            isMobile ? 'text-sm' : 'text-[11px]'
                          )}
                        >
                          <span className='inline'>{model.label}</span>
                        </div>
                        <Check
                          className={cn(
                            'h-4 w-4 flex-shrink-0',
                            selectedModel === model.value
                              ? 'opacity-100'
                              : 'opacity-0'
                          )}
                        />
                      </div>
                    </CommandItem>
                  ))}
                </CommandGroup>
              )
            )
          )}
        </CommandList>
      </Command>
    )

    return isMobile ? (
      <Drawer open={open} onOpenChange={setOpen}>
        <DrawerTrigger asChild disabled={disabled}>
          <ModelTriggerButton
            id={triggerId}
            currentLabel={currentModel?.label || t('Model')}
            triggerClassName={className}
            isDisabled={disabled}
            aria-expanded={open}
          />
        </DrawerTrigger>
        <DrawerContent className='flex max-h-[85dvh] flex-col'>
          <DrawerHeader className='shrink-0 pb-4'>
            <DrawerTitle className='flex items-center gap-2 text-left text-lg font-medium'>
              {t('Select Model')}
            </DrawerTitle>
          </DrawerHeader>
          <div className='flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain'>
            {renderModelCommandContent()}
          </div>
        </DrawerContent>
      </Drawer>
    ) : (
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger
          render={
            <ModelTriggerButton
              id={triggerId}
              currentLabel={currentModel?.label || t('Model')}
              triggerClassName={className}
              isDisabled={disabled}
              aria-expanded={open}
            />
          }
          // Base UI's trigger merges its own hover/press props into the rendered
          // button and would otherwise re-enable it, so the disabled state is
          // asserted last. It also keeps assistive technology from announcing an
          // interactive combobox.
          disabled={disabled}
        />
        <PopoverContent
          className='bg-popover z-40 w-[90vw] max-w-[20em] rounded-lg border p-0 !shadow-none sm:w-[20em]'
          align='start'
          side='bottom'
          sideOffset={4}
          collisionPadding={8}
        >
          {renderModelCommandContent()}
        </PopoverContent>
      </Popover>
    )
  }
)

ModelSelector.displayName = 'ModelSelector'

/**
 * Group Selector Component
 * Styled following Scira's form-component design patterns
 */
export const GroupSelector: React.FC<GroupSelectorProps> = React.memo(
  ({ selectedGroup, groups, onGroupChange, className, disabled = false }) => {
    const { t } = useTranslation()
    const [open, setOpen] = useState(false)
    const isMobile = useIsMobile()

    const currentGroup = useMemo(
      () => groups.find((g) => g.value === selectedGroup),
      [groups, selectedGroup]
    )

    const handleGroupChange = useCallback(
      (value: string) => {
        onGroupChange(value)
        setOpen(false)
      },
      [onGroupChange]
    )

    // Shared command content
    const renderGroupCommandContent = () => (
      <Command
        className={cn(
          isMobile
            ? 'h-full flex-1 rounded-lg border-0 bg-transparent'
            : 'rounded-lg'
        )}
        filter={(value, search) => {
          const group = groups.find((g) => g.value === value)
          if (!group || !search) return 1

          const searchTerm = search.toLowerCase()
          const searchableFields = [
            group.label,
            group.description || '',
            group.value,
          ]
            .join(' ')
            .toLowerCase()

          return searchableFields.includes(searchTerm) ? 1 : 0
        }}
      >
        <CommandInput placeholder={t('Search groups...')} className='h-9' />
        <CommandEmpty>{t('No group found.')}</CommandEmpty>
        <CommandList
          className={isMobile ? '!max-h-full flex-1 p-2' : 'max-h-[240px]'}
        >
          <CommandGroup>
            <div className='text-muted-foreground px-2 py-1 text-[10px] font-medium'>
              {t('Model Group')}
            </div>
            {groups.map((group) => (
              <CommandItem
                key={group.value}
                value={group.value}
                onSelect={handleGroupChange}
                className={cn(
                  'mb-0.5 flex items-center justify-between rounded-lg px-2 py-2 text-xs',
                  'transition-all duration-200',
                  'hover:bg-accent',
                  'data-[selected=true]:bg-accent'
                )}
              >
                <div className='flex min-w-0 flex-1 items-center gap-2 pr-4'>
                  <div className='flex min-w-0 flex-1 flex-col'>
                    <span className='text-foreground truncate text-[11px] font-medium'>
                      {group.label}
                    </span>
                    {(group.desc || group.description) && (
                      <div className='text-muted-foreground truncate text-[9px] leading-tight'>
                        {formatGroupDetail(group, t)}
                      </div>
                    )}
                  </div>
                </div>
                <Check
                  className={cn(
                    'ml-auto h-4 w-4',
                    selectedGroup === group.value ? 'opacity-100' : 'opacity-0'
                  )}
                />
              </CommandItem>
            ))}
          </CommandGroup>
        </CommandList>
      </Command>
    )

    return isMobile ? (
      <Drawer open={open} onOpenChange={setOpen}>
        <DrawerTrigger asChild>
          <GroupTriggerButton
            currentLabel={currentGroup?.label || t('Group')}
            triggerClassName={className}
            isDisabled={disabled}
            aria-expanded={open}
          />
        </DrawerTrigger>
        <DrawerContent className='max-h-[80vh]'>
          <DrawerHeader className='pb-4 text-left'>
            <DrawerTitle>{t('Choose Group')}</DrawerTitle>
          </DrawerHeader>
          <div className='max-h-[calc(80vh-100px)] overflow-y-auto px-4 pb-6'>
            <div className='space-y-2'>
              {groups.map((group) => (
                <Button
                  key={group.value}
                  variant='outline'
                  onClick={() => handleGroupChange(group.value)}
                  className={cn(
                    'flex h-auto w-full items-center justify-between rounded-lg p-4 text-left whitespace-normal',
                    'border-border hover:bg-accent',
                    selectedGroup === group.value
                      ? 'bg-accent border-primary/20'
                      : 'bg-background'
                  )}
                >
                  <div className='flex min-w-0 flex-1 items-center gap-3'>
                    <div className='flex min-w-0 flex-1 flex-col'>
                      <span className='text-foreground text-sm font-medium'>
                        {group.label}
                      </span>
                      {(group.desc || group.description) && (
                        <div className='text-muted-foreground mt-0.5 text-xs'>
                          {formatGroupDetail(group, t)}
                        </div>
                      )}
                    </div>
                  </div>
                  <Check
                    className={cn(
                      'ml-3 h-5 w-5 shrink-0',
                      selectedGroup === group.value
                        ? 'opacity-100'
                        : 'opacity-0'
                    )}
                  />
                </Button>
              ))}
            </div>
          </div>
        </DrawerContent>
      </Drawer>
    ) : (
      <Popover open={open} onOpenChange={setOpen}>
        <PopoverTrigger
          render={
            <GroupTriggerButton
              currentLabel={currentGroup?.label || t('Group')}
              triggerClassName={className}
              isDisabled={disabled}
              aria-expanded={open}
            />
          }
        />
        <PopoverContent
          className='bg-popover z-50 w-[90vw] max-w-[14em] rounded-lg border p-0 !shadow-none sm:w-[14em]'
          align='start'
          side='bottom'
          sideOffset={4}
          collisionPadding={8}
        >
          {renderGroupCommandContent()}
        </PopoverContent>
      </Popover>
    )
  }
)

GroupSelector.displayName = 'GroupSelector'

// Export combined selector component
export interface ModelGroupSelectorProps {
  // Model props
  selectedModel: string
  models: ModelOption[]
  onModelChange: (value: string) => void
  // Group props
  selectedGroup: string
  groups: GroupOption[]
  onGroupChange: (value: string) => void
  channels?: { label: string; value: number }[]
  channelOptions?: {
    channels: { label: string; value: number }[]
    isPending: boolean
    error?: string
    onRetry: () => void
    hasNextPage?: boolean
    isFetchingNextPage?: boolean
    onLoadMore?: () => void
    search?: string
    onSearch?: (value: string) => void
    onOpen?: () => void
    onClose?: () => void
    selectedChannelLabel?: string
    selectedChannelPending?: boolean
    selectedChannelError?: string
    onRetrySelectedChannel?: () => void
  }
  selectedChannel?: number
  onChannelChange?: (value: number | undefined) => void
  // Common props
  className?: string
  disabled?: boolean
  /** Catalog still loading; the open panel shows progress, not an empty result. */
  isLoadingModels?: boolean
}

/**
 * Combined Model and Group Selector Component
 * Provides both model and group selection in a unified interface
 */
export const ModelGroupSelector: React.FC<ModelGroupSelectorProps> = ({
  selectedModel,
  models,
  onModelChange,
  selectedGroup,
  groups,
  onGroupChange,
  channels,
  channelOptions,
  selectedChannel,
  onChannelChange,
  className,
  disabled = false,
  isLoadingModels = false,
}) => {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [searchQuery, setSearchQuery] = useState('')
  const [navigation, setNavigation] = useState<'groups' | 'channels'>(
    selectedChannel !== undefined ? 'channels' : 'groups'
  )
  const availableChannels = channelOptions?.channels ?? channels
  const showChannels =
    availableChannels !== undefined && navigation === 'channels'
  const currentChannel = availableChannels?.find(
    (channel) => channel.value === selectedChannel
  )
  const isMobile = useIsMobile()
  const groupScrollContainerRef = useRef<HTMLDivElement | null>(null)
  const selectedGroupOptionRef = useRef<HTMLButtonElement | null>(null)
  const selectedModelOptionRef = useRef<HTMLDivElement | null>(null)

  const currentModel = useMemo(
    () => models.find((model) => model.value === selectedModel),
    [models, selectedModel]
  )
  const currentGroup = useMemo(
    () => groups.find((group) => group.value === selectedGroup),
    [groups, selectedGroup]
  )
  let currentChannelLabel = currentGroup?.label || t('Group')
  if (selectedChannel !== undefined) {
    // API-driven callers supply an authoritative label independently of search.
    // A cached candidate is never a fallback for a missing selected source.
    const label = channelOptions
      ? channelOptions.selectedChannelLabel
      : currentChannel?.label
    currentChannelLabel = label ?? `${t('Channel')} #${selectedChannel}`
  }
  const sortedModels = useMemo(
    () => [...models].sort(compareModelOptions),
    [models]
  )
  const filteredModels = useMemo(() => {
    const query = searchQuery.trim().toLowerCase()
    if (!query) {
      return sortedModels
    }

    return sortedModels.filter((model) => {
      const searchableText = [
        model.label,
        model.value,
        model.description || '',
        model.category || '',
      ]
        .join(' ')
        .toLowerCase()

      return searchableText.includes(query)
    })
  }, [sortedModels, searchQuery])

  const handleModelChange = useCallback(
    (value: string) => {
      onModelChange(value)
      setOpen(false)
      setSearchQuery('')
      if (navigation === 'channels') channelOptions?.onClose?.()
    },
    [channelOptions, navigation, onModelChange]
  )

  const handleGroupChange = useCallback(
    (value: string) => {
      onGroupChange(value)
    },
    [onGroupChange]
  )

  const handleOpenChange = useCallback(
    (nextOpen: boolean) => {
      if (nextOpen === open) return
      setOpen(nextOpen)
      if (navigation !== 'channels') return
      if (nextOpen) channelOptions?.onOpen?.()
      else channelOptions?.onClose?.()
    },
    [channelOptions, navigation, open]
  )

  const handleNavigationChange = useCallback(
    (values: string[]) => {
      const next = values[0]
      if (next !== 'groups' && next !== 'channels') return
      if (next === navigation) return
      setNavigation(next)
      if (next === 'channels') {
        if (open) channelOptions?.onOpen?.()
      } else {
        if (open) channelOptions?.onClose?.()
        onChannelChange?.(undefined)
      }
    },
    [channelOptions, navigation, onChannelChange, open]
  )

  const handleChannelSelect = useCallback(
    (value: number) => {
      onChannelChange?.(value)
    },
    [onChannelChange]
  )

  useEffect(() => {
    if (!open) {
      return
    }

    let secondFrameId = 0
    const firstFrameId = window.requestAnimationFrame(() => {
      secondFrameId = window.requestAnimationFrame(() => {
        scrollSelectedOptionIntoView(
          selectedGroupOptionRef.current,
          groupScrollContainerRef.current
        )
        scrollSelectedOptionIntoView(selectedModelOptionRef.current)
      })
    })

    return () => {
      window.cancelAnimationFrame(firstFrameId)
      window.cancelAnimationFrame(secondFrameId)
    }
  }, [open, selectedGroup, selectedModel, selectedChannel, showChannels])

  const renderTrigger = () => (
    <Button
      aria-expanded={open}
      className={cn(
        'h-8 min-w-0 max-w-[15rem] justify-start gap-2 border px-2.5 font-medium shadow-none',
        'bg-background/80 hover:bg-accent/70 text-foreground',
        'focus:!ring-0 focus:!outline-none',
        className
      )}
      disabled={disabled}
      role='combobox'
      size='sm'
      title={currentChannelLabel}
      variant='outline'
    >
      <CpuIcon className='text-muted-foreground size-4 shrink-0' />
      <span className='min-w-0 truncate text-xs'>
        {currentModel?.label || t('Model')}
      </span>
      <span className='bg-muted text-muted-foreground hidden max-w-20 min-w-0 rounded px-1.5 py-0.5 text-[10px] sm:inline-flex'>
        <span className='min-w-0 truncate' title={currentChannelLabel}>
          {currentChannelLabel}
        </span>
      </span>
      <ChevronsUpDown className='text-muted-foreground ml-auto size-3.5 shrink-0 opacity-60' />
    </Button>
  )

  const renderGroupList = () => (
    <div
      className={cn(
        'min-w-0 space-y-2',
        isMobile && 'min-h-0',
        !isMobile && modelGroupSelectorLayoutClasses.groupColumn
      )}
    >
      {availableChannels !== undefined && onChannelChange ? (
        <ToggleGroup
          aria-label={t('Model navigation')}
          className='w-full'
          size='sm'
          variant='outline'
          value={[showChannels ? 'channels' : 'groups']}
          onValueChange={handleNavigationChange}
        >
          <ToggleGroupItem className='flex-1 text-xs' value='groups'>
            {t('Groups')}
          </ToggleGroupItem>
          <ToggleGroupItem className='flex-1 text-xs' value='channels'>
            {t('Channels')}
          </ToggleGroupItem>
        </ToggleGroup>
      ) : (
        <div className='text-muted-foreground px-1 text-[11px] leading-4 font-medium'>
          {t('Model Group')}
        </div>
      )}
      {showChannels && channelOptions?.onSearch && (
        <Input
          aria-label={t('Search channels')}
          className='h-8 min-w-0 text-xs'
          disabled={disabled}
          onChange={(event) => channelOptions.onSearch?.(event.target.value)}
          placeholder={t('Search channels')}
          value={channelOptions.search ?? ''}
        />
      )}
      <div
        className={cn(
          'grid gap-1',
          isMobile
            ? 'max-h-[30dvh] overflow-y-auto overscroll-contain'
            : modelGroupSelectorLayoutClasses.groupScroll,
          showChannels &&
            channelOptions?.error !== undefined &&
            'auto-rows-auto'
        )}
        ref={groupScrollContainerRef}
      >
        {showChannels
          ? availableChannels.map((channel) => (
              <Button
                aria-pressed={selectedChannel === channel.value}
                className='h-auto min-w-0 justify-between px-2.5 py-2 text-left text-xs'
                disabled={disabled}
                key={channel.value}
                onClick={() => handleChannelSelect(channel.value)}
                ref={
                  selectedChannel === channel.value
                    ? selectedGroupOptionRef
                    : undefined
                }
                title={channel.label}
                variant={
                  selectedChannel === channel.value ? 'secondary' : 'ghost'
                }
              >
                <span className='min-w-0 truncate'>{channel.label}</span>
                <Check
                  className={cn(
                    'size-3.5 shrink-0',
                    selectedChannel === channel.value
                      ? 'opacity-100'
                      : 'opacity-0'
                  )}
                />
              </Button>
            ))
          : groups.map((group) => {
              const isSelected = selectedGroup === group.value

              return (
                <button
                  className={cn(
                    'flex min-w-0 items-center justify-between gap-2 rounded-md px-2.5 py-2 text-left text-[12px] leading-4 transition-colors',
                    isSelected
                      ? 'bg-primary/10 text-foreground'
                      : 'text-muted-foreground hover:bg-accent hover:text-foreground'
                  )}
                  disabled={disabled}
                  key={group.value}
                  onClick={() => handleGroupChange(group.value)}
                  ref={isSelected ? selectedGroupOptionRef : undefined}
                  type='button'
                >
                  <span className='min-w-0 truncate font-medium'>
                    {group.label}
                  </span>
                  <Check
                    className={cn(
                      'size-3.5 shrink-0',
                      isSelected ? 'opacity-100' : 'opacity-0'
                    )}
                  />
                </button>
              )
            })}
        {showChannels && channelOptions?.isPending && (
          <div className='px-2 py-3' role='status'>
            <LoadingState inline message={t('Loading...')} size='sm' />
          </div>
        )}
        {showChannels &&
          !channelOptions?.isPending &&
          channelOptions?.error !== undefined && (
            <div role='alert'>
              <ErrorState
                className='min-h-0 gap-2 p-2'
                title={channelOptions.error}
                onRetry={channelOptions.onRetry}
              />
            </div>
          )}
        {showChannels &&
          !channelOptions?.isPending &&
          channelOptions?.error === undefined &&
          !channelOptions?.hasNextPage &&
          availableChannels.length === 0 && (
            <p className='text-muted-foreground px-2 py-3 text-xs'>
              {t('No channels available')}
            </p>
          )}
      </div>
      {showChannels &&
        channelOptions?.hasNextPage &&
        channelOptions.error === undefined && (
          <Button
            className='w-full shrink-0 text-xs'
            disabled={
              disabled ||
              channelOptions.isPending ||
              channelOptions.isFetchingNextPage
            }
            onClick={channelOptions.onLoadMore}
            size='sm'
            type='button'
            variant='outline'
          >
            {t('Load more')}
          </Button>
        )}
    </div>
  )

  const renderModelList = () => (
    <Command
      className={cn(
        'min-w-0 rounded-lg border-0 bg-transparent p-1',
        !isMobile && modelGroupSelectorLayoutClasses.modelCommand
      )}
      filter={() => 1}
      shouldFilter={false}
    >
      <CommandInput
        className='h-8 text-[13px]'
        onValueChange={setSearchQuery}
        placeholder={t('Search models...')}
        value={searchQuery}
      />
      <CommandList
        className={
          isMobile
            ? 'max-h-[45dvh] overflow-y-auto overscroll-contain'
            : modelGroupSelectorLayoutClasses.modelList
        }
      >
        {filteredModels.length === 0 ? (
          <div
            className='text-muted-foreground px-3 py-8 text-center text-[12px] leading-5'
            role={isLoadingModels ? 'status' : undefined}
          >
            {isLoadingModels ? t('Loading...') : t('No model found.')}
          </div>
        ) : (
          <CommandGroup className='p-1'>
            {filteredModels.map((model) => (
              <CommandItem
                className={cn(
                  modelGroupSelectorLayoutClasses.modelItem,
                  selectedModel === model.value
                    ? modelGroupSelectorLayoutClasses.selectedModelItem
                    : modelGroupSelectorLayoutClasses.unselectedModelItem
                )}
                key={model.value}
                onSelect={handleModelChange}
                ref={
                  selectedModel === model.value
                    ? selectedModelOptionRef
                    : undefined
                }
                value={model.value}
              >
                <span
                  className={cn(
                    'min-w-0 truncate',
                    selectedModel === model.value
                      ? modelGroupSelectorLayoutClasses.selectedModelText
                      : modelGroupSelectorLayoutClasses.unselectedModelText
                  )}
                >
                  {model.label}
                </span>
                <Check
                  className={cn(
                    'size-3.5 shrink-0',
                    selectedModel === model.value ? 'opacity-100' : 'opacity-0'
                  )}
                />
              </CommandItem>
            ))}
          </CommandGroup>
        )}
      </CommandList>
    </Command>
  )

  const renderContent = () => (
    <div
      className={
        isMobile
          ? 'grid min-h-0 gap-3 p-2 md:grid-cols-[9.5rem_minmax(0,1fr)]'
          : modelGroupSelectorLayoutClasses.desktopContent
      }
    >
      {renderGroupList()}
      <div
        className={cn(
          'min-h-0 min-w-0 overflow-y-auto overscroll-contain rounded-lg border',
          !isMobile && modelGroupSelectorLayoutClasses.modelColumn
        )}
      >
        {selectedChannel !== undefined &&
        channelOptions?.selectedChannelError ? (
          <div role='alert'>
            <ErrorState
              className='min-h-0 gap-2 p-2'
              title={channelOptions.selectedChannelError}
              onRetry={channelOptions.onRetrySelectedChannel}
            />
          </div>
        ) : (
          renderModelList()
        )}
      </div>
    </div>
  )

  return isMobile ? (
    <Drawer open={open} onOpenChange={handleOpenChange}>
      <DrawerTrigger asChild>{renderTrigger()}</DrawerTrigger>
      <DrawerContent className='flex max-h-[85dvh] flex-col'>
        <DrawerHeader className='shrink-0 pb-3 text-left'>
          <DrawerTitle>{t('Select Model')}</DrawerTitle>
        </DrawerHeader>
        <div className='min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 pb-[max(1.25rem,env(safe-area-inset-bottom))]'>
          {renderContent()}
        </div>
      </DrawerContent>
    </Drawer>
  ) : (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger render={renderTrigger()} />
      <PopoverContent
        align='end'
        className={cn(
          'bg-popover z-50 w-[34rem] max-w-[calc(100vw-2rem)] rounded-xl border p-0 shadow-none',
          modelGroupSelectorLayoutClasses.desktopPanel
        )}
        collisionPadding={8}
        side='top'
        sideOffset={8}
      >
        {renderContent()}
      </PopoverContent>
    </Popover>
  )
}
