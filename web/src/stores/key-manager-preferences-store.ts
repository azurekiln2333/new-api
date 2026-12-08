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
import { create } from 'zustand'

type KeyManagerPreferences = {
  statusFilter: number | null
  setStatusFilter: (status: number | null) => void
}

const storageKey = 'newapi:key-manager:v1:status'

function readKeyStatusPreference(): number | null {
  try {
    const value = localStorage.getItem(storageKey)
    if (value === '1' || value === '2' || value === '3') return Number(value)
  } catch {
    // Storage can be unavailable; the in-memory preference still works.
  }
  return null
}

export const useKeyManagerPreferencesStore = create<KeyManagerPreferences>(
  (set) => ({
    statusFilter: readKeyStatusPreference(),
    setStatusFilter: (statusFilter) => {
      if (statusFilter !== null && ![1, 2, 3].includes(statusFilter)) return
      set({ statusFilter })
      try {
        localStorage.setItem(
          storageKey,
          statusFilter === null ? 'all' : String(statusFilter)
        )
      } catch {
        // A blocked write must not prevent filtering the current manager.
      }
    },
  })
)
