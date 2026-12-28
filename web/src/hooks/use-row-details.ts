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
import { useState, type KeyboardEvent, type MouseEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { useAuthStore } from '@/stores/auth-store'

// Match the usage-log row activation contract: controls, focusable triggers,
// portals, text selection, and modified clicks keep their existing behavior.
const ROW_INTERACTIVE_SELECTOR =
  'button, a, input, select, textarea, label, summary, [role=button], [role=link], [role=checkbox], [role=switch], [role=combobox], [role=menuitem], [role=option], [contenteditable]:not([contenteditable=false]), [tabindex]:not([tabindex="-1"]), [data-slot$="-trigger"]'

export function useRowDetails<TData extends { id: number | string }>(
  items: TData[],
  scope: string
) {
  const { t } = useTranslation()
  const viewer = useAuthStore((state) => state.auth.user)
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const [target, setTarget] = useState<{
    id: number | string
    scope: string
    viewer: typeof viewer
    sessionID: typeof sessionID
  } | null>(null)
  const detail =
    target?.scope === scope &&
    target.viewer === viewer &&
    target.sessionID === sessionID
      ? items.find((item) => item.id === target.id)
      : undefined
  // Resolve the live page record instead of retaining a stale copy of a code.
  if (target && !detail) setTarget(null)

  function onClick(event: MouseEvent<HTMLDivElement>): void {
    if (
      event.defaultPrevented ||
      event.button !== 0 ||
      event.altKey ||
      event.ctrlKey ||
      event.metaKey ||
      event.shiftKey ||
      window.getSelection()?.toString()
    ) {
      return
    }
    const element = event.target
    if (
      !(element instanceof Element) ||
      !event.currentTarget.contains(element)
    ) {
      return
    }
    const row = element.closest<HTMLElement>('[data-details-row-id]')
    if (!row || !event.currentTarget.contains(row)) return
    const control = element.closest(ROW_INTERACTIVE_SELECTOR)
    if (control && control !== row && row.contains(control)) return
    const item = items.find(
      (entry) => String(entry.id) === row.dataset.detailsRowId
    )
    if (!item) return
    row.focus({ preventScroll: true })
    setTarget({ id: item.id, scope, viewer, sessionID })
  }

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>): void {
    if (
      event.key !== 'Enter' ||
      event.defaultPrevented ||
      event.repeat ||
      event.nativeEvent.isComposing ||
      event.altKey ||
      event.ctrlKey ||
      event.metaKey ||
      event.shiftKey
    ) {
      return
    }
    const row = event.target
    if (
      !(row instanceof HTMLElement) ||
      !row.matches('[data-details-row-id]') ||
      !event.currentTarget.contains(row)
    ) {
      return
    }
    const item = items.find(
      (entry) => String(entry.id) === row.dataset.detailsRowId
    )
    if (!item) return
    event.preventDefault()
    setTarget({ id: item.id, scope, viewer, sessionID })
  }

  function getRowProps(item: TData, label: string) {
    return {
      'data-details-row-id': item.id,
      tabIndex: 0,
      'aria-label': label,
      'aria-haspopup': 'dialog' as const,
      title: t('Click to view full details'),
    }
  }

  return {
    detail,
    onClick,
    onKeyDown,
    getRowProps,
    close: () => setTarget(null),
  }
}
