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
import { createJSONStorage, persist } from 'zustand/middleware'

type ModelRoutingPreferences = {
  showDisabledKeys: boolean
  setShowDisabledKeys: (show: boolean) => void
}

export const useModelRoutingPreferencesStore =
  create<ModelRoutingPreferences>()(
    persist(
      (set) => ({
        showDisabledKeys: false,
        setShowDisabledKeys: (showDisabledKeys) => set({ showDisabledKeys }),
      }),
      {
        name: 'model-routing-preferences',
        storage: createJSONStorage(() => ({
          getItem: (key) => {
            try {
              return localStorage.getItem(key)
            } catch {
              return null
            }
          },
          setItem: (key, value) => {
            try {
              localStorage.setItem(key, value)
            } catch {
              // A blocked write must not prevent filtering the current page.
            }
          },
          removeItem: (key) => {
            try {
              localStorage.removeItem(key)
            } catch {
              // Storage can be unavailable; the in-memory preference still works.
            }
          },
        })),
        partialize: (state) => ({ showDisabledKeys: state.showDisabledKeys }),
        merge: (persisted, current) => ({
          ...current,
          showDisabledKeys:
            typeof persisted === 'object' &&
            persisted !== null &&
            'showDisabledKeys' in persisted &&
            persisted.showDisabledKeys === true,
        }),
      }
    )
  )
