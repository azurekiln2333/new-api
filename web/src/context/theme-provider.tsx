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
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react'

import {
  useGlobalTheme,
  useUpdateGlobalTheme,
} from '@/hooks/use-global-theme'
import {
  hasThemePreference,
  readThemePreference,
  THEME_STORAGE_KEYS,
  writeThemePreference,
} from '@/lib/theme-storage'

type Theme = 'dark' | 'light' | 'system'
type ResolvedTheme = Exclude<Theme, 'system'>

const DEFAULT_THEME = 'system'
const THEMES = new Set<Theme>(['dark', 'light', 'system'])

type ThemeProviderProps = {
  children: React.ReactNode
  defaultTheme?: Theme
  storageKey?: string
}

type ThemeProviderState = {
  defaultTheme: Theme
  resolvedTheme: ResolvedTheme
  theme: Theme
  setTheme: (theme: Theme) => void
  resetTheme: () => void
}

const initialState: ThemeProviderState = {
  defaultTheme: DEFAULT_THEME,
  resolvedTheme: 'light',
  theme: DEFAULT_THEME,
  setTheme: () => null,
  resetTheme: () => null,
}

const ThemeContext = createContext<ThemeProviderState>(initialState)

function getSystemTheme(): ResolvedTheme {
  if (typeof window === 'undefined') return 'light'
  return window.matchMedia('(prefers-color-scheme: dark)').matches
    ? 'dark'
    : 'light'
}

function resolveTheme(theme: Theme): ResolvedTheme {
  return theme === 'system' ? getSystemTheme() : theme
}

export function ThemeProvider({
  children,
  defaultTheme = DEFAULT_THEME,
  storageKey = THEME_STORAGE_KEYS.mode,
  ...props
}: ThemeProviderProps) {
  const [themeValue, _setTheme] = useState<Theme>(() =>
    readThemePreference(storageKey, THEMES, defaultTheme)
  )
  // A local mode is only persisted when the user picks one through ThemeSwitch
  // or CommandMenu; until then the administrator's global mode applies.
  const [hasLocalMode, setHasLocalMode] = useState<boolean>(() =>
    hasThemePreference(storageKey, THEMES)
  )

  // The administrator-wide mode is the default for visitors who have not made
  // their own choice. A user (root included) who picked light/dark/system
  // locally with ThemeSwitch or CommandMenu keeps that choice across reloads.
  // The ConfigDrawer shows and writes the global value through
  // useGlobalThemeMode, so a root user's saved global mode is never masked by
  // their local preference.
  const globalTheme = useGlobalTheme()
  const theme = hasLocalMode ? themeValue : (globalTheme.mode ?? themeValue)

  const [resolvedTheme, setResolvedTheme] = useState<ResolvedTheme>(() =>
    resolveTheme(theme)
  )

  useEffect(() => {
    const root = window.document.documentElement
    const mediaQuery = window.matchMedia('(prefers-color-scheme: dark)')

    const applyTheme = () => {
      const nextResolvedTheme = theme === 'system' ? getSystemTheme() : theme
      root.classList.remove('light', 'dark')
      root.classList.add(nextResolvedTheme)
      setResolvedTheme(nextResolvedTheme)
    }

    applyTheme()

    mediaQuery.addEventListener('change', applyTheme)

    return () => mediaQuery.removeEventListener('change', applyTheme)
  }, [theme])

  // ThemeSwitch and CommandMenu only change the caller's own mode. Saving the
  // administrator-wide mode is the ConfigDrawer selection's job (see
  // useGlobalThemeMode), so a root user's personal toggle never rewrites what
  // every visitor sees.
  const setTheme = useCallback(
    (nextTheme: Theme) => {
      writeThemePreference(storageKey, nextTheme)
      _setTheme(nextTheme)
      setHasLocalMode(true)
    },
    [storageKey]
  )

  // Clearing the local choice falls back to the administrator default (when
  // one is set) or to `defaultTheme`.
  const resetTheme = useCallback(() => {
    writeThemePreference(storageKey, null)
    _setTheme(defaultTheme)
    setHasLocalMode(false)
  }, [defaultTheme, storageKey])

  const contextValue = useMemo(
    () => ({
      defaultTheme,
      resolvedTheme,
      resetTheme,
      theme,
      setTheme,
    }),
    [defaultTheme, resolvedTheme, resetTheme, theme, setTheme]
  )

  return (
    <ThemeContext value={contextValue} {...props}>
      {children}
    </ThemeContext>
  )
}

// eslint-disable-next-line react-refresh/only-export-components
export const useTheme = () => {
  const context = useContext(ThemeContext)

  if (!context) throw new Error('useTheme must be used within a ThemeProvider')

  return context
}

/**
 * The administrator-wide mode edited by the ConfigDrawer.
 *
 * The drawer reads and writes the shared option directly instead of going
 * through `useTheme().theme`, which belongs to the caller's local mode. A root
 * user saved in the browser therefore sees and edits the global default without
 * changing the browser's explicit personal choice.
 */
// eslint-disable-next-line react-refresh/only-export-components
export function useGlobalThemeMode() {
  const globalTheme = useGlobalTheme()
  const updateGlobalTheme = useUpdateGlobalTheme()
  const mode: Theme = globalTheme.mode ?? DEFAULT_THEME
  const setGlobalMode = useCallback(
    (nextMode: Theme) => updateGlobalTheme({ mode: nextMode }),
    [updateGlobalTheme]
  )
  const resetGlobalMode = useCallback(
    () => updateGlobalTheme({ mode: DEFAULT_THEME }),
    [updateGlobalTheme]
  )
  return { mode, setGlobalMode, resetGlobalMode }
}
