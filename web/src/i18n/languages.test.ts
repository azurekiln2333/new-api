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
import { describe, expect, test, vi } from 'vitest'

import i18n, { i18nReady } from './config'
import { convertDetectedLanguage } from './languages'

describe('convertDetectedLanguage', () => {
  test('maps browser BCP-47 Chinese tags onto interface codes', () => {
    expect(convertDetectedLanguage('zh-TW')).toBe('zhTW')
    expect(convertDetectedLanguage('zh-HK')).toBe('zhTW')
    expect(convertDetectedLanguage('zh-MO')).toBe('zhTW')
    expect(convertDetectedLanguage('zh-Hant-TW')).toBe('zhTW')
    expect(convertDetectedLanguage('zh')).toBe('zhCN')
    expect(convertDetectedLanguage('zh-CN')).toBe('zhCN')
    expect(convertDetectedLanguage('zh-Hans')).toBe('zhCN')
  })

  test('keeps already-normalized interface codes stable (localStorage round-trip)', () => {
    // i18next caches `zhTW`/`zhCN` (the supportedLngs codes) to localStorage,
    // and the detector runs this converter on the cached value at every page
    // load — if `zhTW` does not survive the round-trip, a user who picked
    // Traditional Chinese is flipped to Simplified on the next load and the
    // cache is overwritten, making the flip permanent.
    expect(convertDetectedLanguage('zhTW')).toBe('zhTW')
    expect(convertDetectedLanguage('zhCN')).toBe('zhCN')
  })

  test('passes non-Chinese values through unchanged', () => {
    expect(convertDetectedLanguage('en')).toBe('en')
    expect(convertDetectedLanguage('fr-FR')).toBe('fr-FR')
    expect(convertDetectedLanguage('ja')).toBe('ja')
  })

  test('loads the selected locale, falls back for unsupported input, and recovers on a supported choice', async () => {
    const originalLanguage = i18n.language
    await i18nReady
    try {
      for (const [language, loadingText] of [
        ['en', 'Loading...'],
        ['zhCN', '加载中...'],
        ['zhTW', '載入中...'],
        ['fr', 'Chargement...'],
        ['ru', 'Загрузка...'],
        ['ja', '読み込み中...'],
        ['vi', 'Đang tải...'],
      ]) {
        await i18n.changeLanguage(language)
        expect(i18n.t('Loading...')).toBe(loadingText)
      }
      await i18n.changeLanguage('fr')
      expect(i18n.t('Route intelligence through the kiln.')).toBe(
        'Acheminez l’intelligence par le four.'
      )

      await i18n.changeLanguage('unsupported')
      expect(i18n.t('Loading...')).toBe('Loading...')
      expect(i18n.t('Route intelligence through the kiln.')).toBe(
        'Route intelligence through the kiln.'
      )
    } finally {
      await i18n.changeLanguage(originalLanguage)
    }
  })
})

test('a stalled locale cannot keep the application on its boot screen', async () => {
  const previous = localStorage.getItem('i18nextLng')
  localStorage.setItem('i18nextLng', 'fr')
  vi.resetModules()
  vi.doMock('i18next', () => ({ default: i18n.createInstance() }))
  let release!: () => void
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  vi.doMock('./locales/fr.json', async () => {
    await pending
    return vi.importActual('./locales/fr.json')
  })
  try {
    const config = await import('./config')
    await config.i18nReady
    expect(config.default.language).toBe('fr')
    expect(config.default.t('Loading...')).toBe('Loading...')
    release()
    await vi.waitFor(() => {
      expect(config.default.t('Loading...')).toBe('Chargement...')
    })
  } finally {
    release()
    vi.doUnmock('./locales/fr.json')
    vi.doUnmock('i18next')
    if (previous === null) {
      localStorage.removeItem('i18nextLng')
    } else {
      localStorage.setItem('i18nextLng', previous)
    }
  }
})

describe('locale files', () => {
  test('keep every message inside the loaded translation namespace', async () => {
    const locales = import.meta.glob<{
      default: Record<string, unknown> & { translation: Record<string, string> }
    }>('./locales/*.json')
    expect(Object.keys(locales)).toHaveLength(7)
    for (const load of Object.values(locales)) {
      const { translation, ...misplaced } = (await load()).default
      const unloaded = Object.keys(misplaced).filter(
        (key) => !(key in translation)
      )
      expect(unloaded).toEqual([])
      expect(translation['Import from check-in tool']).toBeTruthy()
    }
  })
})
