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
import { Combobox as ComboboxPrimitive } from '@base-ui/react/combobox'
import { ChevronsUpDown } from 'lucide-react'
import * as React from 'react'
import { useTranslation } from 'react-i18next'

import {
  ComboboxContent,
  ComboboxEmpty,
  ComboboxItem,
  ComboboxList,
  useComboboxAnchor,
} from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import { cn } from '@/lib/utils'

export type ComboboxInputOption = {
  value: string
  label: string
  icon?: React.ReactNode
  disabled?: boolean
  description?: string
}

interface ComboboxInputProps {
  options: readonly ComboboxInputOption[]
  value?: string
  onValueChange: (value: string) => void
  placeholder?: string
  emptyText?: string
  className?: string
  popupClassName?: string
  id?: string
  allowCustomValue?: boolean
  openOnFocus?: boolean
  disabled?: boolean
  onKeyDown?: React.KeyboardEventHandler<HTMLInputElement>
  'aria-label'?: string
  'aria-labelledby'?: string
  'aria-invalid'?: React.AriaAttributes['aria-invalid']
}

export function ComboboxInput({
  options,
  value = '',
  onValueChange,
  placeholder = 'Select or type...',
  emptyText = 'No option found.',
  className,
  popupClassName,
  id,
  allowCustomValue = false,
  openOnFocus = false,
  disabled = false,
  onKeyDown,
  'aria-label': ariaLabel,
  'aria-labelledby': ariaLabelledBy,
  'aria-invalid': ariaInvalid,
}: ComboboxInputProps) {
  const { t } = useTranslation()
  const [open, setOpen] = React.useState(false)
  const [searchValue, setSearchValue] = React.useState('')
  const [searchChanged, setSearchChanged] = React.useState(false)
  const anchor = useComboboxAnchor()
  const inputRef = React.useRef<HTMLInputElement>(null)
  const popupRef = React.useRef<HTMLDivElement>(null)
  const pointerFocusRef = React.useRef(false)
  const selectedOption = options.find((option) => option.value === value)
  const displayValue =
    open && !disabled ? searchValue : (selectedOption?.label ?? value)

  const closeSuggestions = () => {
    setOpen(false)
    setSearchValue('')
    setSearchChanged(false)
  }

  return (
    <ComboboxPrimitive.Root
      items={options}
      value={selectedOption ?? null}
      disabled={disabled}
      open={open && !disabled}
      inputValue={displayValue}
      onInputValueChange={(nextValue, details) => {
        if (details.reason !== 'input-change') return
        setSearchValue(nextValue)
        setSearchChanged(true)
        if (allowCustomValue) onValueChange(nextValue)
      }}
      onOpenChange={(nextOpen) => {
        if (nextOpen) setOpen(true)
        else closeSuggestions()
      }}
      onValueChange={(option) => {
        if (!option || option.disabled || disabled) return
        onValueChange(option.value)
        closeSuggestions()
      }}
      filter={(option, query) => {
        if (!searchChanged) return true
        const search = query.toLowerCase().trim()
        return (
          option.label.toLowerCase().includes(search) ||
          option.value.toLowerCase().includes(search)
        )
      }}
      isItemEqualToValue={(item, selected) => item.value === selected.value}
    >
      <div ref={anchor} className='relative'>
        <ComboboxPrimitive.Input
          render={<Input />}
          ref={inputRef}
          id={id}
          disabled={disabled}
          aria-label={ariaLabel}
          aria-labelledby={ariaLabelledBy}
          aria-invalid={ariaInvalid}
          autoComplete='off'
          placeholder={placeholder}
          onPointerDown={() => {
            pointerFocusRef.current = true
            if (document.activeElement === inputRef.current && !open) {
              setSearchValue(allowCustomValue ? value : '')
              setSearchChanged(false)
              setOpen(true)
            }
          }}
          onFocus={() => {
            setSearchValue(allowCustomValue ? value : '')
            setSearchChanged(false)
            if (openOnFocus || pointerFocusRef.current) setOpen(true)
            pointerFocusRef.current = false
          }}
          onBlur={(event) => {
            const nextFocus = event.relatedTarget
            if (
              nextFocus instanceof Node &&
              popupRef.current?.contains(nextFocus)
            ) {
              return
            }
            closeSuggestions()
          }}
          onKeyDown={(event) => {
            if (
              !open &&
              (event.key === 'ArrowDown' || event.key === 'ArrowUp')
            ) {
              setSearchValue(allowCustomValue ? value : '')
              setSearchChanged(false)
            }
            if (open && event.key === 'Escape') {
              event.preventDefault()
              event.stopPropagation()
              closeSuggestions()
            }
            if (
              open &&
              event.key === 'Enter' &&
              !popupRef.current?.querySelector('[data-highlighted]')
            ) {
              if (allowCustomValue && searchValue.trim()) {
                event.preventDefault()
                onValueChange(searchValue.trim())
              } else if (!onKeyDown) {
                event.preventDefault()
              }
              closeSuggestions()
            }
            if (!event.defaultPrevented) onKeyDown?.(event)
          }}
          className={cn('pr-9', className)}
        />
        <ChevronsUpDown className='pointer-events-none absolute top-1/2 right-3 size-4 shrink-0 -translate-y-1/2 opacity-50' />
      </div>
      <ComboboxContent
        ref={popupRef}
        anchor={anchor}
        sideOffset={4}
        className={popupClassName}
      >
        <ComboboxList className='max-h-[min(200px,var(--available-height))]'>
          {(option: ComboboxInputOption) => (
            <ComboboxItem
              key={option.value}
              value={option}
              disabled={option.disabled}
            >
              {option.icon && <span aria-hidden>{option.icon}</span>}
              <span className='min-w-0 truncate'>{option.label}</span>
            </ComboboxItem>
          )}
        </ComboboxList>
        <ComboboxEmpty className='flex-col px-2 py-6 text-sm'>
          <span>{t(emptyText)}</span>
          {allowCustomValue && searchValue.trim() && (
            <div className='text-muted-foreground mt-1 text-xs'>
              {t('Press Enter to use "{{value}}"', {
                value: searchValue.trim(),
              })}
            </div>
          )}
        </ComboboxEmpty>
      </ComboboxContent>
    </ComboboxPrimitive.Root>
  )
}
