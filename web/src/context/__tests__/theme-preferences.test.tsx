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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import {
  ThemeCustomizationProvider,
  useThemeCustomization,
} from '@/context/theme-customization-provider'
import { ThemeProvider, useTheme } from '@/context/theme-provider'
import { initializeFrontendCache } from '@/lib/frontend-cache'
import { ROLE } from '@/lib/roles'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

const savedPreferences = {
  'newapi:theme:v1:mode': 'dark',
  'newapi:theme:v1:preset': 'rose-garden',
  'newapi:theme:v1:font': 'serif',
  'newapi:theme:v1:radius': 'lg',
  'newapi:theme:v1:scale': 'sm',
  'newapi:theme:v1:content-layout': 'centered',
}

function ThemeControls() {
  const theme = useTheme()
  const customization = useThemeCustomization()

  return (
    <>
      <output aria-label='Theme mode'>{theme.theme}</output>
      <button type='button' onClick={() => customization.setFont('sans')}>
        Sans font
      </button>
      <button type='button' onClick={() => customization.setFont('default')}>
        Auto font
      </button>
      <button
        type='button'
        onClick={() => customization.setPreset('anthropic')}
      >
        Anthropic preset
      </button>
      <button type='button' onClick={() => customization.setPreset('default')}>
        Default preset
      </button>
      <button type='button' onClick={() => theme.setTheme('dark')}>
        Dark mode
      </button>
      <button
        type='button'
        onClick={() => {
          theme.setTheme('dark')
          customization.setPreset('rose-garden')
          customization.setFont('serif')
          customization.setRadius('lg')
          customization.setScale('sm')
          customization.setContentLayout('centered')
        }}
      >
        Customize
      </button>
      <button
        type='button'
        onClick={() => {
          theme.resetTheme()
          customization.resetCustomization()
        }}
      >
        Reset
      </button>
    </>
  )
}

function ThemeFixture(props: { status?: Record<string, unknown> }) {
  // The providers read the shared `/api/status` cache, so the fixture supplies
  // the same QueryClientProvider the app mounts in `main.tsx`.
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(STATUS_QUERY_KEY, {
    ...props.status,
  })

  return (
    <QueryClientProvider client={client}>
      <ThemeProvider>
        <ThemeCustomizationProvider>
          <ThemeControls />
        </ThemeCustomizationProvider>
      </ThemeProvider>
    </QueryClientProvider>
  )
}

beforeEach(() => {
  localStorage.clear()
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  localStorage.clear()
  useAuthStore.getState().auth.setUser(null)
  for (const cookie of document.cookie.split(';')) {
    const name = cookie.trim().split('=')[0]
    document.cookie = `${name}=; path=/; max-age=0`
  }
  document.documentElement.classList.remove('light', 'dark')
  for (const name of document.body.getAttributeNames()) {
    if (name.startsWith('data-theme-')) document.body.removeAttribute(name)
  }
})

describe('theme preference persistence', () => {
  it('starts with defaults when only shared legacy theme cookies exist', () => {
    document.cookie = 'theme_preset=ocean-breeze; path=/'
    document.cookie = 'vite-ui-theme=dark; path=/'
    document.cookie = 'theme_font=serif; path=/'
    document.cookie = 'theme_radius=xl; path=/'
    document.cookie = 'theme_scale=lg; path=/'
    document.cookie = 'theme_content_layout=centered; path=/'

    render(<ThemeFixture />)

    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('system')
    expect(document.documentElement).toHaveClass('light')
    expect(document.body).not.toHaveAttribute('data-theme-preset')
    expect(document.body).toHaveAttribute('data-theme-font', 'system')
    expect(document.body).not.toHaveAttribute('data-theme-radius')
    expect(document.body).not.toHaveAttribute('data-theme-scale')
    expect(document.body).toHaveAttribute('data-theme-content-layout', 'full')
  })

  it('restores all customized preferences after remounting without writing cookies', async () => {
    const user = userEvent.setup()
    const first = render(<ThemeFixture />)

    await user.click(screen.getByRole('button', { name: 'Customize' }))
    first.unmount()
    render(<ThemeFixture />)

    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('dark')
    expect(document.documentElement).toHaveClass('dark')
    expect(document.body).toHaveAttribute('data-theme-preset', 'rose-garden')
    expect(document.body).toHaveAttribute('data-theme-font', 'serif')
    expect(document.body).toHaveAttribute('data-theme-radius', 'lg')
    expect(document.body).toHaveAttribute('data-theme-scale', 'sm')
    expect(document.body).toHaveAttribute(
      'data-theme-content-layout',
      'centered'
    )
    for (const [key, value] of Object.entries(savedPreferences)) {
      expect(localStorage.getItem(key)).toBe(value)
    }
    expect(document.cookie).toBe('')
  })

  it('keeps a reset after remounting even when the legacy ocean cookie remains', async () => {
    for (const [key, value] of Object.entries(savedPreferences)) {
      localStorage.setItem(key, value)
    }
    localStorage.setItem('unrelated-preference', 'keep')
    document.cookie = 'theme_preset=ocean-breeze; path=/'
    const user = userEvent.setup()
    const first = render(<ThemeFixture />)

    await user.click(screen.getByRole('button', { name: 'Reset' }))
    first.unmount()
    render(<ThemeFixture />)

    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('system')
    expect(document.documentElement).toHaveClass('light')
    expect(document.body).not.toHaveAttribute('data-theme-preset')
    expect(document.body).toHaveAttribute('data-theme-font', 'system')
    expect(document.body).not.toHaveAttribute('data-theme-radius')
    expect(document.body).not.toHaveAttribute('data-theme-scale')
    expect(document.body).toHaveAttribute('data-theme-content-layout', 'full')
    for (const key of Object.keys(savedPreferences)) {
      expect(localStorage.getItem(key)).toBeNull()
    }
    expect(localStorage.getItem('unrelated-preference')).toBe('keep')
    expect(document.cookie).toContain('theme_preset=ocean-breeze')
  })

  it.each(['', 'unknown'])(
    'uses defaults when stored preferences are %j',
    (value) => {
      for (const key of Object.keys(savedPreferences)) {
        localStorage.setItem(key, value)
      }

      render(<ThemeFixture />)

      expect(screen.getByLabelText('Theme mode')).toHaveTextContent('system')
      expect(document.body).not.toHaveAttribute('data-theme-preset')
      expect(document.body).toHaveAttribute('data-theme-font', 'system')
      expect(document.body).not.toHaveAttribute('data-theme-radius')
      expect(document.body).not.toHaveAttribute('data-theme-scale')
      expect(document.body).toHaveAttribute('data-theme-content-layout', 'full')
    }
  )

  it('renders defaults when reading local storage fails', () => {
    vi.spyOn(localStorage, 'getItem').mockImplementation(() => {
      throw new DOMException('Storage unavailable', 'SecurityError')
    })

    render(<ThemeFixture />)

    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('system')
    expect(document.body).not.toHaveAttribute('data-theme-preset')
  })

  it('still applies and resets preferences when storage writes fail', async () => {
    vi.spyOn(localStorage, 'setItem').mockImplementation(() => {
      throw new DOMException('Storage full', 'QuotaExceededError')
    })
    vi.spyOn(localStorage, 'removeItem').mockImplementation(() => {
      throw new DOMException('Storage unavailable', 'SecurityError')
    })
    const user = userEvent.setup()
    render(<ThemeFixture />)

    await user.click(screen.getByRole('button', { name: 'Customize' }))

    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('dark')
    expect(document.body).toHaveAttribute('data-theme-preset', 'rose-garden')

    await user.click(screen.getByRole('button', { name: 'Reset' }))

    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('system')
    expect(document.body).not.toHaveAttribute('data-theme-preset')
  })

  it('preserves saved theme preferences during frontend cache initialization', () => {
    for (const [key, value] of Object.entries(savedPreferences)) {
      localStorage.setItem(key, value)
    }
    localStorage.setItem('stale-ui-cache', 'old')

    initializeFrontendCache()
    initializeFrontendCache()
    render(<ThemeFixture />)

    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('dark')
    expect(document.body).toHaveAttribute('data-theme-preset', 'rose-garden')
    for (const [key, value] of Object.entries(savedPreferences)) {
      expect(localStorage.getItem(key)).toBe(value)
    }
    expect(localStorage.getItem('stale-ui-cache')).toBeNull()
  })
})

describe('global theme settings', () => {
  it('applies the administrator mode until the user picks their own mode', async () => {
    const user = userEvent.setup()
    for (const [key, value] of Object.entries(savedPreferences)) {
      // Keep the style preferences but start without an explicit local mode.
      if (key !== 'newapi:theme:v1:mode') localStorage.setItem(key, value)
    }

    render(
      <ThemeFixture
        status={{
          ThemeSettings: JSON.stringify({
            mode: 'light',
            preset: 'ocean-breeze',
            font: 'sans',
            radius: 'none',
            scale: 'xl',
            contentLayout: 'full',
          }),
        }}
      />
    )

    // No local mode yet: the administrator default applies, and the style
    // fields (preset/font/radius/scale/layout) still come from the global theme.
    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('light')
    expect(document.documentElement).toHaveClass('light')
    expect(document.body).toHaveAttribute('data-theme-preset', 'ocean-breeze')
    expect(document.body).toHaveAttribute('data-theme-font', 'sans')
    expect(document.body).toHaveAttribute('data-theme-content-layout', 'full')
    // Radius/scale of 'none'/'xl' are non-default, so both land on the body.
    expect(document.body).toHaveAttribute('data-theme-radius', 'none')
    expect(document.body).toHaveAttribute('data-theme-scale', 'xl')

    // A regular user toggles dark: the personal choice beats the global mode
    // immediately while the global styles stay untouched.
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'bob', role: ROLE.USER })
    await user.click(screen.getByRole('button', { name: 'Dark mode' }))

    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('dark')
    expect(document.documentElement).toHaveClass('dark')
    expect(document.body).toHaveAttribute('data-theme-preset', 'ocean-breeze')
  })

  it('keeps an explicit saved local mode over the administrator mode', () => {
    for (const [key, value] of Object.entries(savedPreferences)) {
      localStorage.setItem(key, value)
    }

    render(
      <ThemeFixture
        status={{ ThemeSettings: JSON.stringify({ mode: 'light' }) }}
      />
    )

    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('dark')
    expect(document.documentElement).toHaveClass('dark')
  })

  it('falls back to the administrator mode after resetting local mode', async () => {
    const user = userEvent.setup()
    render(
      <ThemeFixture
        status={{ ThemeSettings: JSON.stringify({ mode: 'light' }) }}
      />
    )

    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('light')

    // Pick a personal mode first so the reset has a local choice to clear.
    await user.click(screen.getByRole('button', { name: 'Dark mode' }))
    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('dark')
    expect(document.documentElement).toHaveClass('dark')
    expect(localStorage.getItem('newapi:theme:v1:mode')).toBe('dark')

    await user.click(screen.getByRole('button', { name: 'Reset' }))

    // Reset removes the local mode, so the administrator default applies again.
    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('light')
    expect(document.documentElement).toHaveClass('light')
    expect(localStorage.getItem('newapi:theme:v1:mode')).toBeNull()
  })

  it('uses the default instead of local preferences for fields an active global theme leaves unset', () => {
    localStorage.setItem('newapi:theme:v1:preset', 'rose-garden')
    localStorage.setItem('newapi:theme:v1:font', 'serif')

    render(
      <ThemeFixture
        status={{ ThemeSettings: JSON.stringify({ scale: 'lg' }) }}
      />
    )

    // Every visitor sees the same theme, so older local choices do not leak in.
    expect(document.body).not.toHaveAttribute(
      'data-theme-preset',
      'rose-garden'
    )
    expect(document.body).not.toHaveAttribute('data-theme-font', 'serif')
    expect(document.body).toHaveAttribute('data-theme-scale', 'lg')
  })

  it('ignores unusable global theme values instead of applying them', () => {
    localStorage.setItem('newapi:theme:v1:preset', 'lake-view')

    render(
      <ThemeFixture
        status={{
          ThemeSettings:
            '{"preset":"not-a-preset","mode":"purple","radius":42}',
        }}
      />
    )

    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('system')
    expect(document.body).toHaveAttribute('data-theme-preset', 'lake-view')
    expect(document.body).not.toHaveAttribute('data-theme-radius')
  })

  it('treats an empty or absent global theme as unset', () => {
    localStorage.setItem('newapi:theme:v1:preset', 'rose-garden')

    render(<ThemeFixture status={{ ThemeSettings: '' }} />)

    expect(document.body).toHaveAttribute('data-theme-preset', 'rose-garden')
    expect(screen.getByLabelText('Theme mode')).toHaveTextContent('system')
  })
})

describe('theme font selection', () => {
  it('keeps manually selected Sans after remounting and switching presets', async () => {
    const user = userEvent.setup()
    const first = render(<ThemeFixture />)

    await user.click(screen.getByRole('button', { name: 'Sans font' }))
    first.unmount()
    render(<ThemeFixture />)

    expect(document.body).toHaveAttribute('data-theme-font', 'sans')
    expect(localStorage.getItem('newapi:theme:v1:font')).toBe('sans')

    await user.click(screen.getByRole('button', { name: 'Anthropic preset' }))

    expect(document.body).toHaveAttribute('data-theme-font', 'sans')
  })

  it('restores the browser font after selecting Auto and remounting', async () => {
    localStorage.setItem('newapi:theme:v1:font', 'sans')
    const user = userEvent.setup()
    const first = render(<ThemeFixture />)

    await user.click(screen.getByRole('button', { name: 'Auto font' }))

    expect(document.body).toHaveAttribute('data-theme-font', 'system')
    expect(localStorage.getItem('newapi:theme:v1:font')).toBeNull()

    first.unmount()
    render(<ThemeFixture />)

    expect(document.body).toHaveAttribute('data-theme-font', 'system')
  })

  it('uses the preset font in Auto and restores the browser font on the default preset', async () => {
    const user = userEvent.setup()
    render(<ThemeFixture />)

    await user.click(screen.getByRole('button', { name: 'Anthropic preset' }))

    expect(document.body).toHaveAttribute('data-theme-font', 'serif')

    await user.click(screen.getByRole('button', { name: 'Default preset' }))

    expect(document.body).toHaveAttribute('data-theme-font', 'system')
    expect(localStorage.getItem('newapi:theme:v1:font')).toBeNull()
  })
})
