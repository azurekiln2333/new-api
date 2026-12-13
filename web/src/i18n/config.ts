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
import i18n, { type BackendModule } from 'i18next'
import LanguageDetector from 'i18next-browser-languagedetector'
import { initReactI18next } from 'react-i18next'

import { convertDetectedLanguage } from './languages'
import en from './locales/en.json'

const languageChunks = {
  zhCN: () => import('./locales/zh.json'),
  fr: () => import('./locales/fr.json'),
  ru: () => import('./locales/ru.json'),
  ja: () => import('./locales/ja.json'),
  vi: () => import('./locales/vi.json'),
  zhTW: () => import('./locales/zh-TW.json'),
} as const

const languageBackend: BackendModule = {
  type: 'backend',
  init() {},
  read(language, namespace, callback) {
    const load = languageChunks[language as keyof typeof languageChunks]
    // Bound startup even when the chunk request never settles. The bundled
    // English resources cover missing keys until the selected locale arrives.
    let timedOut = false
    const timeout = setTimeout(() => {
      timedOut = true
      callback(null, {})
    }, 1000)
    const readNamespace = async () => {
      try {
        const locale = load ? (await load()).default : en
        const resources = namespace === 'translation' ? locale.translation : {}
        if (timedOut) {
          i18n.addResourceBundle(language, namespace, resources)
        } else {
          callback(null, resources)
        }
      } catch (error) {
        if (!timedOut) {
          callback(error instanceof Error ? error : String(error), {})
        }
      } finally {
        clearTimeout(timeout)
      }
    }
    void readNamespace()
  },
}

export const i18nReady = new Promise<void>((resolve) => {
  i18n
    .use(languageBackend)
    .use(LanguageDetector)
    .use(initReactI18next)
    .init(
      {
        resources: { en },
        partialBundledLanguages: true,
        react: { bindI18nStore: 'added' },
        maxRetries: 1,
        retryTimeout: 200,
        fallbackLng: 'en',
        supportedLngs: ['en', 'zhCN', 'fr', 'ru', 'ja', 'vi', 'zhTW'],
        load: 'currentOnly',
        nsSeparator: false, // Allow literal colons in keys (e.g. URLs, labels)
        debug: import.meta.env.DEV,
        interpolation: {
          escapeValue: false, // not needed for react as it escapes by default
        },
        detection: {
          order: ['localStorage', 'navigator'],
          caches: ['localStorage'],
          // Browsers report zh-CN/zh-TW/zh; map them onto the zhCN/zhTW codes
          // used by resources (non-Chinese codes pass through unchanged).
          convertDetectedLanguage,
        },
      },
      () => resolve()
    )
})

export default i18n
