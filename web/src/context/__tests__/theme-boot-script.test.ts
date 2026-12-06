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
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

import { render, screen } from '@testing-library/react'
import { createElement } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { THEME_STORAGE_KEYS } from '@/lib/theme-storage'

// The inline script in index.html must apply the theme class before React
// mounts; Dark Reader checks `html.dark` only once while the page loads.
const html = readFileSync(
  resolve(import.meta.dirname, '../../../index.html'),
  'utf8'
)
const bootScript = html.match(/<script>([\s\S]*?)<\/script>/)?.[1] ?? ''

function runBootScript() {
  new Function(bootScript)()
}

function mockSystemDarkMode(dark: boolean) {
  vi.spyOn(window, 'matchMedia').mockImplementation(
    (query: string) =>
      ({
        matches: dark && query === '(prefers-color-scheme: dark)',
        media: query,
      }) as MediaQueryList
  )
}

beforeEach(() => {
  localStorage.clear()
})

afterEach(() => {
  vi.restoreAllMocks()
  localStorage.clear()
  document.documentElement.classList.remove('light', 'dark')
})

describe('index.html first-load state', () => {
  beforeEach(() => {
    const page = new DOMParser().parseFromString(html, 'text/html')
    const root = page.getElementById('root')
    if (!root) throw new Error('The HTML template must contain #root')
    document.body.append(document.importNode(root, true))
  })

  afterEach(() => {
    document.getElementById('root')?.remove()
  })

  it('shows a self-contained loader before the application bundle runs', () => {
    const root = document.getElementById('root')!
    const loader = root.querySelector<HTMLElement>('[aria-busy="true"]')
    expect(loader).not.toBeNull()
    expect(loader).toHaveAttribute('role', 'status')
    const style = window.getComputedStyle(loader!)
    expect(style.position).toBe('fixed')
    expect(Number.parseFloat(style.inset)).toBe(0)
    expect(style.display).toBe('grid')
    expect(style.placeItems).toBe('center')
    expect(root.querySelector('script, link, img')).toBeNull()

    const rules = Array.from(root.querySelector('style')!.sheet!.cssRules)
    const bar = rules.find(
      (rule) => (rule as CSSStyleRule).selectorText === '#boot:before'
    ) as CSSStyleRule
    const spinner = rules.find(
      (rule) => (rule as CSSStyleRule).selectorText === '#boot:after'
    ) as CSSStyleRule
    expect(bar.style.getPropertyValue('height')).toBe('2px')
    expect(bar.style.getPropertyValue('background')).toBe('currentColor')
    expect(bar.style.getPropertyValue('animation')).toContain('infinite')
    expect(spinner.style.getPropertyValue('width')).toBe('24px')
    expect(spinner.style.getPropertyValue('height')).toBe('24px')
    expect(spinner.style.getPropertyValue('border-right-color')).toBe(
      'transparent'
    )
    expect(spinner.style.getPropertyValue('animation')).toContain('infinite')
  })

  it.each([
    { saved: 'light', systemDark: true, background: 'rgb(255, 255, 255)' },
    { saved: 'dark', systemDark: false, background: 'rgb(30, 30, 30)' },
    { saved: 'system', systemDark: true, background: 'rgb(30, 30, 30)' },
    { saved: 'system', systemDark: false, background: 'rgb(255, 255, 255)' },
  ])(
    'uses $saved theme with systemDark=$systemDark before React mounts',
    ({ saved, systemDark, background }) => {
      localStorage.setItem(THEME_STORAGE_KEYS.mode, saved)
      mockSystemDarkMode(systemDark)
      runBootScript()

      const loader = document.querySelector<HTMLElement>('[aria-busy="true"]')!
      expect(window.getComputedStyle(loader).backgroundColor).toBe(background)
    }
  )

  it('supports system dark mode without JavaScript and reduced motion', () => {
    const rules = Array.from(
      document.querySelector<HTMLStyleElement>('#root style')!.sheet!.cssRules
    )
    const dark = rules.find(
      (rule) =>
        (rule as CSSMediaRule).conditionText?.replace(/\s/g, '') ===
        '(prefers-color-scheme:dark)'
    ) as CSSMediaRule
    const reduced = rules.find(
      (rule) =>
        (rule as CSSMediaRule).conditionText?.replace(/\s/g, '') ===
        '(prefers-reduced-motion:reduce)'
    ) as CSSMediaRule

    const darkStyle = dark.cssRules[0] as CSSStyleRule
    expect(darkStyle.selectorText).toBe('html:not(.light) #boot')
    const darkSurface = document.createElement('div')
    darkSurface.style.background =
      darkStyle.style.getPropertyValue('background')
    expect(darkSurface.style.backgroundColor).toBe('rgb(30, 30, 30)')
    const reducedStyle = reduced.cssRules[0] as CSSStyleRule
    expect(reducedStyle.selectorText.replace(/\s/g, '')).toBe(
      '#boot:before,#boot:after'
    )
    expect(reducedStyle.style.getPropertyValue('animation')).toBe('none')
  })

  it('replaces the loader and its styles on the first React render', () => {
    const root = document.getElementById('root')!

    render(createElement('main', null, 'Application ready'), {
      container: root,
    })

    expect(screen.getByRole('main')).toHaveTextContent('Application ready')
    expect(root.querySelector('[aria-busy], style')).toBeNull()
  })
})

describe('index.html theme boot script', () => {
  it('applies the saved dark preference to html before React mounts', () => {
    mockSystemDarkMode(false)
    localStorage.setItem(THEME_STORAGE_KEYS.mode, 'dark')

    runBootScript()

    expect(document.documentElement).toHaveClass('dark')
    expect(document.documentElement).not.toHaveClass('light')
  })

  it('applies the saved light preference even when the system is dark', () => {
    mockSystemDarkMode(true)
    localStorage.setItem(THEME_STORAGE_KEYS.mode, 'light')

    runBootScript()

    expect(document.documentElement).toHaveClass('light')
    expect(document.documentElement).not.toHaveClass('dark')
  })

  it('follows the system dark mode when no preference is saved', () => {
    mockSystemDarkMode(true)

    runBootScript()

    expect(document.documentElement).toHaveClass('dark')
  })

  it('follows the system light mode when the saved value is invalid', () => {
    mockSystemDarkMode(false)
    localStorage.setItem(THEME_STORAGE_KEYS.mode, 'sepia')

    runBootScript()

    expect(document.documentElement).toHaveClass('light')
  })
})
