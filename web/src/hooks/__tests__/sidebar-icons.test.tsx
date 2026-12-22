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
import { renderHook } from '@testing-library/react'
import { t } from 'i18next'
import type { ElementType } from 'react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import { SYSTEM_SETTINGS_VIEW } from '@/components/layout/config/system-settings.config'
import type { NavGroup } from '@/components/layout/types'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { useSidebarData } from '../use-sidebar-data'

type SidebarEntry = { title: string; icon?: ElementType }

const session = {
  sid: 'sidebar-icons-session',
  current: true,
  login_method: 'password',
  ip: '127.0.0.1',
  user_agent: 'vitest',
  created_at: 0,
  last_active_at: 0,
  expires_at: 0,
}

// Entries are keyed by the lucide component identity, so two entries sharing
// one icon collapse onto the same key.
function iconName(icon?: ElementType): string {
  if (!icon) return ''
  const named = icon as { displayName?: string; name?: string }
  return named.displayName ?? named.name ?? 'anonymous-icon'
}

function entriesOf(groups: NavGroup[]): SidebarEntry[] {
  return groups.flatMap((group) =>
    group.items.flatMap((item) => [
      { title: item.title, icon: item.icon },
      ...(item.items ?? []).map((subItem) => ({
        title: subItem.title,
        icon: subItem.icon,
      })),
    ])
  )
}

function duplicatedIcons(entries: SidebarEntry[]): string[] {
  const titlesByIcon = new Map<string, string[]>()
  for (const entry of entries) {
    const name = iconName(entry.icon)
    if (!name) continue
    titlesByIcon.set(name, [...(titlesByIcon.get(name) ?? []), entry.title])
  }
  return [...titlesByIcon.entries()]
    .filter(([, titles]) => titles.length > 1)
    .map(([name, titles]) => `${name}: ${titles.join(', ')}`)
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'root',
    role: ROLE.SUPER_ADMIN,
  })
  useAuthStore.setState((state) => ({
    auth: { ...state.auth, session },
  }))
})

afterEach(() => {
  useAuthStore.getState().auth.reset()
})

describe('sidebar icons', () => {
  it('gives every root sidebar entry, submenu included, its own icon', () => {
    const { result } = renderHook(() => useSidebarData())
    const entries = entriesOf(result.current.navGroups)

    expect(entries.length).toBeGreaterThan(20)
    expect(entries.filter((entry) => !entry.icon)).toEqual([])
    expect(duplicatedIcons(entries)).toEqual([])
  })

  it('gives the system settings sidebar entries their own icon', () => {
    // Only the top-level entries render an icon in this sidebar; the section
    // registries below them draw plain text.
    const entries = SYSTEM_SETTINGS_VIEW.getNavGroups(t, {}).flatMap((group) =>
      group.items.map((item) => ({ title: item.title, icon: item.icon }))
    )

    expect(entries.map((entry) => entry.title)).toHaveLength(8)
    expect(entries.filter((entry) => !entry.icon)).toEqual([])
    expect(duplicatedIcons(entries)).toEqual([])
  })
})
