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
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Link,
  Outlet,
  RouterProvider,
} from '@tanstack/react-router'
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance, type i18n } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { CommandMenu } from '@/components/command-menu'
import { SYSTEM_SETTINGS_VIEW } from '@/components/layout/config/system-settings.config'
import { Search } from '@/components/search'
import { SearchProvider } from '@/context/search-provider'
import en from '@/i18n/locales/en.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { Route as AuthRoute } from '@/routes/_authenticated/system-settings/auth/$section'
import { Route as ContentRoute } from '@/routes/_authenticated/system-settings/content/$section'
import { Route as SettingsRoute } from '@/routes/_authenticated/system-settings/route'
import { Route as SecurityRoute } from '@/routes/_authenticated/system-settings/security/$section'
import { Route as SiteRoute } from '@/routes/_authenticated/system-settings/site/$section'
import { useAuthStore } from '@/stores/auth-store'
import { useSystemConfigStore } from '@/stores/system-config-store'

import { AuthSettings } from '../auth'
import { getAuthSectionNavItems } from '../auth/section-registry'
import { ContentSettings } from '../content'
import { getContentSectionNavItems } from '../content/section-registry'
import { SecuritySettings } from '../security'
import { getSecuritySectionNavItems } from '../security/section-registry'
import { SiteSettings } from '../site'
import { getSiteSectionNavItems } from '../site/section-registry'
import type { SystemOptionsResponse } from '../types'

type SectionBeforeLoad = (context: {
  params: { section: string }
  location: { search: Record<string, unknown>; hash: string }
}) => void

let client: QueryClient
let language: i18n
let savedSiteKey: string
const originalAuth = useAuthStore.getState().auth
const originalSystemConfig = useSystemConfigStore.getState()
const resources = { en, zh, 'zh-TW': zhTW, fr, ja, ru, vi: viLocale }
const presetGuidanceCases = [
  [
    'en',
    en,
    'Client presets appear in the Import configuration dialog on API Keys.',
  ],
  ['zh', zh, '客户端预设会出现在 API 密钥页的导入配置对话框中。'],
  ['zh-TW', zhTW, '用戶端預設會出現在 API 金鑰頁的匯入設定對話框中。'],
  [
    'fr',
    fr,
    'Les préréglages clients apparaissent dans la boîte de dialogue Importer la configuration de la page Clés API.',
  ],
  [
    'ja',
    ja,
    'クライアントプリセットは API キー ページの「設定をインポート」ダイアログに表示されます。',
  ],
  [
    'ru',
    ru,
    'Пресеты клиентов отображаются в диалоге «Импорт конфигурации» на странице ключей API.',
  ],
  [
    'vi',
    viLocale,
    'Bộ cài đặt sẵn của ứng dụng khách hiển thị trong hộp thoại Nhập cấu hình ở trang Khóa API.',
  ],
] as const
const savedNotice = '# Saved site pop-up notice'
const savedAnnouncement = {
  id: 1,
  content: 'Saved list announcement',
  publishDate: '2026-12-12T00:00:00Z',
  type: 'default',
  extra: '',
}
const savedStatus = {
  SidebarModulesAdmin: '',
  turnstile_site_key: 'saved-site',
  chats: '[]',
}

async function renderSettings(path = '/system-settings/auth/oauth') {
  const root = createRootRoute({
    component: () => (
      <>
        <SearchProvider>
          <Search />
          <CommandMenu />
        </SearchProvider>
        <Link
          to='/system-settings/security/$section'
          params={{ section: 'rate-limit' }}
        >
          Open rate limits
        </Link>
        <Outlet />
      </>
    ),
  })
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const settings = createRoute({
    getParentRoute: () => authenticated,
    path: '/system-settings',
    beforeLoad: SettingsRoute.options.beforeLoad as () => void,
  })
  const auth = createRoute({
    getParentRoute: () => settings,
    path: 'auth/$section',
    beforeLoad: AuthRoute.options.beforeLoad as SectionBeforeLoad,
    component: AuthSettings,
  })
  const security = createRoute({
    getParentRoute: () => settings,
    path: 'security/$section',
    beforeLoad: SecurityRoute.options.beforeLoad as SectionBeforeLoad,
    component: SecuritySettings,
  })
  const content = createRoute({
    getParentRoute: () => settings,
    path: 'content/$section',
    beforeLoad: ContentRoute.options.beforeLoad as SectionBeforeLoad,
    component: ContentSettings,
  })
  const site = createRoute({
    getParentRoute: () => settings,
    path: 'site/$section',
    beforeLoad: SiteRoute.options.beforeLoad as SectionBeforeLoad,
    component: SiteSettings,
  })
  const forbidden = createRoute({
    getParentRoute: () => root,
    path: '/403',
    component: () => <h1>Forbidden</h1>,
  })
  const router = createRouter({
    routeTree: root.addChildren([
      authenticated.addChildren([
        settings.addChildren([auth, security, content, site]),
      ]),
      forbidden,
    ]),
    history: createMemoryHistory({ initialEntries: [path] }),
  })
  render(
    <I18nextProvider i18n={language}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  await act(() => router.load())
  return router
}

beforeEach(async () => {
  language = createInstance()
  await language.init({
    lng: 'en',
    fallbackLng: 'en',
    resources,
    interpolation: { escapeValue: false },
  })
  savedSiteKey = savedStatus.turnstile_site_key
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  client.setQueryData<SystemOptionsResponse>(['system-options'], {
    success: true,
    message: '',
    data: [
      { key: 'ServerAddress', value: 'https://gateway.example.com' },
      { key: 'GitHubClientId', value: 'saved-github' },
      { key: 'oauth.allowed_origins', value: 'https://second.example.com' },
      { key: 'TurnstileCheckEnabled', value: 'false' },
      { key: 'GroupLevels', value: '{"default":0,"vip":1}' },
      {
        key: 'Chats',
        value: '[{"Configured client":"https://client.example.com"}]',
      },
      { key: 'Notice', value: savedNotice },
      {
        key: 'console_setting.announcements',
        value: JSON.stringify([savedAnnouncement]),
      },
      { key: 'console_setting.announcements_enabled', value: 'true' },
    ],
  })
  client.setQueryData(STATUS_QUERY_KEY, savedStatus)
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/option/') {
      return {
        data: client.getQueryData<SystemOptionsResponse>(['system-options']),
      }
    }
    if (url === '/api/status') {
      return {
        data: {
          success: true,
          data: { ...savedStatus, turnstile_site_key: savedSiteKey },
        },
      }
    }
    if (
      url === '/api/custom-oauth-provider/' ||
      url === '/api/option/model_pricing/issues'
    ) {
      return { data: { success: true, message: '', data: [] } }
    }
    throw new Error(`Unexpected settings request: ${url}`)
  })
  vi.spyOn(api, 'put').mockImplementation(async (_url, body) => {
    const request = body as { options?: { key: string; value: string }[] }
    const siteKey = request.options?.find(
      (option) => option.key === 'TurnstileSiteKey'
    )
    if (siteKey) savedSiteKey = siteKey.value
    return { data: { success: true, message: '' } }
  })
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
})

afterEach(() => {
  cleanup()
  client.clear()
  useAuthStore.setState({ auth: originalAuth })
  useSystemConfigStore.setState(originalSystemConfig, true)
  window.localStorage.clear()
  vi.restoreAllMocks()
})

describe('settings regrouping', () => {
  it.each(Object.keys(resources))(
    '%s navigation keeps one OAuth entry and locates Turnstile under Security',
    async (locale) => {
      await language.changeLanguage(locale)
      expect(getAuthSectionNavItems(language.t)).toEqual([
        {
          title: language.t('Basic Authentication'),
          url: '/system-settings/auth/basic-auth',
          badge: undefined,
        },
        {
          title: language.t('OAuth'),
          url: '/system-settings/auth/oauth',
          badge: undefined,
        },
        {
          title: language.t('Passkey Authentication'),
          url: '/system-settings/auth/passkey',
          badge: undefined,
        },
      ])
      expect(
        getSecuritySectionNavItems(language.t).map((item) => item.url)
      ).toEqual([
        '/system-settings/security/rate-limit',
        '/system-settings/security/ssrf',
        '/system-settings/security/token-limits',
        '/system-settings/security/bot-protection',
      ])
    }
  )

  it('opens the three existing OAuth editors on one page with only the active editor actions', async () => {
    const user = userEvent.setup()
    await renderSettings()
    expect(await screen.findByRole('heading', { name: 'OAuth' })).toBeVisible()
    expect(screen.getByRole('textbox', { name: 'Client ID' })).toHaveValue(
      'saved-github'
    )
    expect(
      screen.getAllByRole('button', { name: 'Save Changes' })
    ).toHaveLength(1)
    await user.click(screen.getByRole('tab', { name: 'OAuth login domains' }))
    expect(
      screen.getByRole('textbox', { name: 'Allowed login websites' })
    ).toHaveValue('https://second.example.com')
    expect(
      screen.getAllByRole('button', { name: 'Save Changes' })
    ).toHaveLength(1)
    await user.click(screen.getByRole('tab', { name: 'Custom OAuth' }))
    expect(
      await screen.findByRole('button', { name: 'Add Provider' })
    ).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Save Changes' })
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Copy callback URL' })
    ).toBeVisible()
    expect(api.put).not.toHaveBeenCalled()
  })

  it('retains both OAuth drafts across tabs and saves only the active editor original keys', async () => {
    const user = userEvent.setup()
    await renderSettings()
    const github = await screen.findByRole('textbox', { name: 'Client ID' })
    await user.clear(github)
    await user.type(github, 'draft-github')
    await user.click(screen.getByRole('tab', { name: 'OAuth login domains' }))
    const domains = screen.getByRole('textbox', {
      name: 'Allowed login websites',
    })
    await user.clear(domains)
    await user.type(domains, 'https://draft.example.com')
    await user.click(screen.getByRole('tab', { name: 'OAuth Integrations' }))
    expect(screen.getByRole('textbox', { name: 'Client ID' })).toHaveValue(
      'draft-github'
    )
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
        options: [{ key: 'GitHubClientId', value: 'draft-github' }],
      })
    )
    await user.click(screen.getByRole('tab', { name: 'OAuth login domains' }))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save Changes' })).toBeEnabled()
    )
    expect(domains).toHaveValue('https://draft.example.com')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith('/api/option/', {
        key: 'oauth.allowed_origins',
        value: 'https://draft.example.com',
      })
    )
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Reset' })).toBeDisabled()
    )
    expect(api.put).toHaveBeenCalledTimes(2)
  })

  it('a rejected integration save preserves both panel drafts and allows retry', async () => {
    const user = userEvent.setup()
    await renderSettings()
    const github = await screen.findByRole('textbox', { name: 'Client ID' })
    await user.clear(github)
    await user.type(github, 'retry-github')
    await user.click(screen.getByRole('tab', { name: 'OAuth login domains' }))
    const domains = screen.getByRole('textbox', {
      name: 'Allowed login websites',
    })
    await user.clear(domains)
    await user.type(domains, 'https://unsaved-retry.example.com')
    await user.click(screen.getByRole('tab', { name: 'OAuth Integrations' }))
    vi.mocked(api.put).mockResolvedValueOnce({
      data: { success: false, message: 'Save rejected' },
    })
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save Changes' })).toBeEnabled()
    )
    expect(github).toHaveValue('retry-github')
    expect(screen.getByRole('button', { name: 'Reset' })).toBeEnabled()
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(api.put).toHaveBeenCalledTimes(2))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Reset' })).toBeDisabled()
    )
    await user.click(screen.getByRole('tab', { name: 'OAuth login domains' }))
    expect(domains).toHaveValue('https://unsaved-retry.example.com')
    expect(screen.getByRole('button', { name: 'Reset' })).toBeEnabled()
  })

  it('saving login domains preserves an integration draft after a redacted secret was saved', async () => {
    const user = userEvent.setup()
    await renderSettings()
    const secret = await screen.findByLabelText('Client Secret', {
      exact: true,
    })
    await user.type(secret, 'configured-github-secret')
    // Simulate the server: a saved secret is redacted from the options echo.
    vi.mocked(api.put).mockImplementationOnce(async (_url, body) => {
      const request = body as { options?: { key: string; value: string }[] }
      client.setQueryData<SystemOptionsResponse>(
        ['system-options'],
        (previous) => {
          if (!previous?.data) return previous
          return {
            ...previous,
            data: previous.data.map((option) => {
              const saved = request.options?.find(
                (item) => item.key === option.key
              )
              return saved ? { ...option, value: '' } : option
            }),
          }
        }
      )
      return { data: { success: true, message: '' } }
    })
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Reset' })).toBeDisabled()
    )
    expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
      options: [
        { key: 'GitHubClientSecret', value: 'configured-github-secret' },
      ],
    })
    const github = screen.getByRole('textbox', { name: 'Client ID' })
    await user.clear(github)
    await user.type(github, 'unsaved-after-secret')
    await user.click(screen.getByRole('tab', { name: 'OAuth login domains' }))
    const domains = screen.getByRole('textbox', {
      name: 'Allowed login websites',
    })
    await user.clear(domains)
    await user.type(domains, 'https://saved-domains.example.com')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Reset' })).toBeDisabled()
    )
    // Saving domains refreshed the shared options echo, so the mounted
    // integrations form received a new default set with a redacted secret and
    // a saved Client ID. Its unsaved Client ID draft stays intact.
    expect(
      client
        .getQueryData<SystemOptionsResponse>(['system-options'])
        ?.data.find((option) => option.key === 'oauth.allowed_origins')?.value
    ).toBe('https://saved-domains.example.com')
    await user.click(screen.getByRole('tab', { name: 'OAuth Integrations' }))
    expect(github).toHaveValue('unsaved-after-secret')
    expect(screen.getByRole('button', { name: 'Reset' })).toBeEnabled()
    expect(api.put).toHaveBeenCalledTimes(2)
    await user.click(screen.getByRole('tab', { name: 'OAuth login domains' }))
    expect(domains).toHaveValue('https://saved-domains.example.com')
    // The saved domains form is clean, so its own actions stay disabled even
    // though the hidden integrations panel still holds an unsaved draft.
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  })

  it('a hidden OAuth domains draft blocks route changes until the administrator chooses Leave', async () => {
    const user = userEvent.setup()
    const router = await renderSettings()
    await screen.findByRole('textbox', { name: 'Client ID' })
    await user.click(screen.getByRole('tab', { name: 'OAuth login domains' }))
    const domains = screen.getByRole('textbox', {
      name: 'Allowed login websites',
    })
    await user.click(domains)
    await user.keyboard('{End}{Enter}https://draft.example.net')
    await user.click(screen.getByRole('tab', { name: 'OAuth Integrations' }))
    await user.click(screen.getByRole('link', { name: 'Open rate limits' }))
    const dialog = await screen.findByRole('alertdialog', {
      name: 'Unsaved changes',
    })
    await user.click(within(dialog).getByRole('button', { name: 'Stay' }))
    expect(router.state.location.pathname).toBe('/system-settings/auth/oauth')
    await user.click(screen.getByRole('tab', { name: 'OAuth login domains' }))
    expect(domains).toHaveValue(
      'https://second.example.com\nhttps://draft.example.net'
    )
    await user.click(screen.getByRole('link', { name: 'Open rate limits' }))
    await user.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', {
        name: 'Leave',
      })
    )
    await waitFor(() =>
      expect(router.state.location.pathname).toBe(
        '/system-settings/security/rate-limit'
      )
    )
    expect(api.put).not.toHaveBeenCalled()
  })

  it.each([
    ['oauth-domains', '/system-settings/auth/oauth'],
    ['custom-oauth', '/system-settings/auth/oauth'],
    ['bot-protection', '/system-settings/security/bot-protection'],
  ])(
    'the old %s bookmark redirects without losing search or hash and without writing settings',
    async (section, target) => {
      const router = await renderSettings(
        `/system-settings/auth/${section}?from=bookmark#configuration`
      )
      await waitFor(() => expect(router.state.location.pathname).toBe(target))
      expect(router.state.location.search).toEqual({ from: 'bookmark' })
      expect(router.state.location.hash).toBe('configuration')
      expect(api.put).not.toHaveBeenCalled()
    }
  )

  it('the old notice bookmark and home stay on the canonical announcements page and persist Notice', async () => {
    const user = userEvent.setup()
    await renderSettings('/system-settings/site/notice')
    await waitFor(() =>
      expect(
        screen.getByRole('heading', { name: 'Site Pop-up Notice', level: 3 })
      ).toBeVisible()
    )
    const notice = screen.getByRole('textbox', { name: 'Announcement content' })
    expect(notice).toHaveValue(savedNotice)
    await user.clear(notice)
    await user.type(notice, '# Saved by the test')
    await user.click(screen.getByRole('button', { name: 'Save notice' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith('/api/option/', {
        key: 'Notice',
        value: '# Saved by the test',
      })
    )
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save notice' })).toBeEnabled()
    )
    await user.click(screen.getByRole('tab', { name: 'Announcement List' }))
    expect(
      screen.getByRole('row', { name: /Saved list announcement/ })
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Save Settings' })).toBeDisabled()
  })

  it('old OAuth and notice routes redirect without writing settings', async () => {
    for (const [path, target] of [
      [
        '/system-settings/auth/oauth-domains?from=bookmark#configuration',
        '/system-settings/auth/oauth',
      ],
      ['/system-settings/auth/custom-oauth', '/system-settings/auth/oauth'],
      [
        '/system-settings/auth/bot-protection',
        '/system-settings/security/bot-protection',
      ],
      [
        '/system-settings/site/notice',
        '/system-settings/content/announcements',
      ],
    ]) {
      const router = await renderSettings(path)
      await waitFor(() => expect(router.state.location.pathname).toBe(target))
      cleanup()
    }
    expect(api.put).not.toHaveBeenCalled()
  })

  it('retains both OAuth drafts across tabs and saves only the active editor original keys', async () => {
    const user = userEvent.setup()
    await renderSettings()
    const github = await screen.findByRole('textbox', { name: 'Client ID' })
    await user.clear(github)
    await user.type(github, 'draft-github')
    await user.click(screen.getByRole('tab', { name: 'OAuth login domains' }))
    const domains = screen.getByRole('textbox', {
      name: 'Allowed login websites',
    })
    await user.clear(domains)
    await user.type(domains, 'https://draft.example.com')
    await user.click(screen.getByRole('tab', { name: 'OAuth Integrations' }))
    expect(screen.getByRole('textbox', { name: 'Client ID' })).toHaveValue(
      'draft-github'
    )
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
        options: [{ key: 'GitHubClientId', value: 'draft-github' }],
      })
    )
    await user.click(screen.getByRole('tab', { name: 'OAuth login domains' }))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save Changes' })).toBeEnabled()
    )
    expect(domains).toHaveValue('https://draft.example.com')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith('/api/option/', {
        key: 'oauth.allowed_origins',
        value: 'https://draft.example.com',
      })
    )
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Reset' })).toBeDisabled()
    )
    expect(api.put).toHaveBeenCalledTimes(2)
  })

  it('command search offers one canonical OAuth destination and the moved Security editor', async () => {
    const user = userEvent.setup()
    await renderSettings()
    await screen.findByRole('textbox', { name: 'Client ID' })
    await user.click(screen.getByRole('button', { name: 'Search' }))
    const search = screen.getByPlaceholderText('Type a command or search...')
    await user.type(search, 'oauth')
    const oauthOptions = await screen.findAllByRole('option', { name: /OAuth/ })
    expect(
      oauthOptions.map((option) =>
        option.textContent?.replaceAll(/\s+/g, ' ').trim()
      )
    ).toEqual(['Authentication OAuth'])
    await user.clear(search)
    await user.type(search, 'bot')
    await user.click(
      screen.getByRole('option', { name: 'Security & Limits Bot Protection' })
    )
    expect(
      await screen.findByRole('textbox', { name: 'Site Key' })
    ).toHaveValue('saved-site')
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(api.put).not.toHaveBeenCalled()
  })

  it('shows the saved public Site Key on Bot Protection and keeps the Secret Key write-only', async () => {
    const user = userEvent.setup()
    await renderSettings('/system-settings/security/bot-protection')
    const siteKey = await screen.findByRole('textbox', { name: 'Site Key' })
    expect(siteKey).toHaveValue('saved-site')
    expect(screen.getByLabelText('Secret Key')).toHaveValue('')
    await user.clear(siteKey)
    await user.type(siteKey, 'next-site')
    await user.type(screen.getByLabelText('Secret Key'), 'next-secret')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
        options: [
          { key: 'TurnstileSiteKey', value: 'next-site' },
          { key: 'TurnstileSecretKey', value: 'next-secret' },
        ],
      })
    )
    await waitFor(() => expect(siteKey).toHaveValue('next-site'))
    expect(screen.getByLabelText('Secret Key')).toHaveValue('')
    expect(savedSiteKey).toBe('next-site')
    await waitFor(() =>
      expect(client.getQueryData(['status'])).toMatchObject({
        turnstile_site_key: 'next-site',
      })
    )
    expect(window.localStorage.getItem('status')).toContain('next-site')
  })

  it('keeps the Bot Protection draft on a rejected save', async () => {
    const user = userEvent.setup()
    vi.mocked(api.put).mockResolvedValueOnce({
      data: { success: false, message: 'Rejected' },
    })
    await renderSettings('/system-settings/security/bot-protection')
    const siteKey = await screen.findByRole('textbox', { name: 'Site Key' })
    await user.clear(siteKey)
    await user.type(siteKey, 'draft-site')
    await user.type(screen.getByLabelText('Secret Key'), 'draft-secret')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save Changes' })).toBeEnabled()
    )
    expect(siteKey).toHaveValue('draft-site')
    expect(screen.getByLabelText('Secret Key')).toHaveValue('draft-secret')
    expect(client.getQueryData(['status'])).toMatchObject({
      turnstile_site_key: 'saved-site',
    })
  })

  it('keeps a late status response from overwriting a pending Bot Protection draft', async () => {
    const user = userEvent.setup()
    // Simulate a status snapshot that only arrives after the options echo and
    // after the administrator has started editing.
    client.removeQueries({ queryKey: STATUS_QUERY_KEY })
    const previousGet = vi.mocked(api.get).getMockImplementation()
    let releaseStatus: (value: unknown) => void = () => {}
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/status') {
        await new Promise((resolve) => {
          releaseStatus = resolve
        })
        return {
          data: {
            success: true,
            data: { ...savedStatus, turnstile_site_key: 'saved-site' },
          },
        }
      }
      if (!previousGet) throw new Error(`Unexpected settings request: ${url}`)
      return previousGet(url)
    })
    await renderSettings('/system-settings/security/bot-protection')
    const siteKey = await screen.findByRole('textbox', { name: 'Site Key' })
    await waitFor(() => expect(siteKey).toHaveValue(''))
    await user.type(siteKey, 'pending-site')
    await user.type(screen.getByLabelText('Secret Key'), 'pending-secret')
    releaseStatus(undefined)
    await act(async () => {
      await Promise.resolve()
    })
    expect(siteKey).toHaveValue('pending-site')
    expect(screen.getByLabelText('Secret Key')).toHaveValue('pending-secret')
  })

  it('shows a saved Site Key even when no status snapshot was cached', async () => {
    const user = userEvent.setup()
    client.removeQueries({ queryKey: STATUS_QUERY_KEY })
    window.localStorage.removeItem('status')
    const previousGet = vi.mocked(api.get).getMockImplementation()
    vi.mocked(api.get).mockImplementation(async (url) => {
      if (url === '/api/status') throw new Error('status unavailable')
      if (!previousGet) throw new Error(`Unexpected settings request: ${url}`)
      return previousGet(url)
    })
    await renderSettings('/system-settings/security/bot-protection')
    const siteKey = await screen.findByRole('textbox', { name: 'Site Key' })
    await user.type(siteKey, 'fresh-site')
    await user.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
        options: [{ key: 'TurnstileSiteKey', value: 'fresh-site' }],
      })
    )
    await waitFor(() =>
      expect(client.getQueryData(['status'])).toMatchObject({
        turnstile_site_key: 'fresh-site',
      })
    )
    expect(siteKey).toHaveValue('fresh-site')
    expect(window.localStorage.getItem('status')).toContain('fresh-site')
  })

  it.each([ROLE.USER, ROLE.ADMIN])(
    'role %s cannot reach the regrouped editors through an old bookmark',
    async (role) => {
      useAuthStore.getState().auth.setUser({ id: 2, username: 'reader', role })
      const router = await renderSettings(
        '/system-settings/auth/bot-protection'
      )
      await waitFor(() => expect(router.state.location.pathname).toBe('/403'))
      expect(
        screen.queryByRole('textbox', { name: 'Site Key' })
      ).not.toBeInTheDocument()
      expect(api.put).not.toHaveBeenCalled()
    }
  )

  it.each(presetGuidanceCases)(
    '%s preserves the approved API Keys preset guidance payload',
    (_locale, resource, expected) => {
      expect(resource.translation).toHaveProperty(
        [
          'Client presets appear in the Import configuration dialog on API Keys.',
        ],
        expected
      )
    }
  )

  it('keeps Chat Presets configured in Console Content and points to the API Keys import dialog', async () => {
    await renderSettings('/system-settings/content/chat')
    expect(
      await screen.findByRole('heading', { name: 'Chat Presets' })
    ).toBeVisible()
    expect(
      screen.getByText(
        'Client presets appear in the Import configuration dialog on API Keys.'
      )
    ).toBeVisible()
    expect(
      screen.getByRole('row', { name: /Configured client/ })
    ).toHaveTextContent('https://client.example.com')
    expect(screen.getByRole('tab', { name: 'Visual' })).toBeVisible()
    expect(screen.getByRole('tab', { name: 'JSON' })).toBeVisible()
    expect(
      screen.getByRole('button', { name: 'Save chat settings' })
    ).toBeVisible()
    expect(api.put).not.toHaveBeenCalled()
  })

  it.each(Object.keys(resources))(
    '%s groups Console Content immediately after Site & Branding without dropping any destinations',
    async (locale) => {
      await language.changeLanguage(locale)
      const groups = SYSTEM_SETTINGS_VIEW.getNavGroups(language.t, {})
      const items = groups[0].items
      expect(items.map((item) => item.title)).toEqual([
        language.t('Site & Branding'),
        language.t('Console Content'),
        language.t('Authentication'),
        language.t('Billing & Payment'),
        language.t('Models'),
        language.t('Request policies'),
        language.t('Security & Limits'),
        language.t('Operations'),
      ])
      expect(items[0].items).toEqual(getSiteSectionNavItems(language.t))
      expect(items[1].items).toEqual(getContentSectionNavItems(language.t))
    }
  )

  it.each(Object.entries(resources))(
    '%s keeps one announcements destination and translates both editor headings distinctly',
    async (locale, resource) => {
      await language.changeLanguage(locale)
      expect(
        getSiteSectionNavItems(language.t).map((item) => item.url)
      ).toEqual([
        '/system-settings/site/system-info',
        '/system-settings/site/header-navigation',
        '/system-settings/site/sidebar-modules',
      ])
      expect(
        getContentSectionNavItems(language.t).filter((item) =>
          item.url.endsWith('/announcements')
        )
      ).toEqual([
        {
          title: language.t('Announcements'),
          url: '/system-settings/content/announcements',
          badge: undefined,
        },
      ])
      expect(resource.translation).toHaveProperty(['Site Pop-up Notice'])
      expect(resource.translation).toHaveProperty(['Announcement List'])
      expect(language.t('Site Pop-up Notice')).not.toBe(
        language.t('Announcement List')
      )
      expect(language.t('Site Pop-up Notice')).not.toBe(
        language.t('Announcements')
      )
      expect(language.t('Announcement List')).not.toBe(
        language.t('Announcements')
      )
    }
  )

  it('the old site notice bookmark redirects with search and hash to both editors without saving', async () => {
    const router = await renderSettings(
      '/system-settings/site/notice?from=bookmark#configuration'
    )
    await waitFor(() =>
      expect(router.state.location.pathname).toBe(
        '/system-settings/content/announcements'
      )
    )
    expect(router.state.location.search).toEqual({ from: 'bookmark' })
    expect(router.state.location.hash).toBe('configuration')
    expect(
      await screen.findByRole('heading', {
        name: 'Site Pop-up Notice',
        level: 3,
      })
    ).toBeVisible()
    expect(
      screen.getByRole('textbox', { name: 'Announcement content' })
    ).toHaveValue(savedNotice)
    const user = userEvent.setup()
    await user.click(screen.getByRole('tab', { name: 'Announcement List' }))
    expect(
      screen.getByRole('heading', { name: 'Announcement List', level: 3 })
    ).toBeVisible()
    expect(
      screen.getByRole('row', { name: /Saved list announcement/ })
    ).toBeVisible()
    expect(api.put).not.toHaveBeenCalled()
  })

  it('returning from the canonical notice page skips the replaced legacy bookmark in history', async () => {
    const router = await renderSettings('/system-settings/content/chat')
    await screen.findByRole('heading', { name: 'Chat Presets' })
    await act(async () => {
      await router.navigate({
        to: '/system-settings/site/$section',
        params: { section: 'notice' },
      })
    })
    await waitFor(() =>
      expect(router.state.location.pathname).toBe(
        '/system-settings/content/announcements'
      )
    )
    await act(async () => {
      router.history.back()
    })
    await waitFor(() =>
      expect(router.state.location.pathname).toBe(
        '/system-settings/content/chat'
      )
    )
    expect(
      await screen.findByRole('heading', { name: 'Chat Presets' })
    ).toBeVisible()
    expect(api.put).not.toHaveBeenCalled()
  })

  it('the unified announcements page switches between both editors via tabs and keeps a bounded Notice textarea', async () => {
    const user = userEvent.setup()
    await renderSettings('/system-settings/content/announcements')
    expect(
      await screen.findByRole('heading', { name: 'Announcements', level: 2 })
    ).toBeVisible()
    expect(
      screen.getByRole('tab', { name: 'Site Pop-up Notice' })
    ).toHaveAttribute('aria-selected', 'true')
    expect(
      screen.getByRole('heading', { name: 'Site Pop-up Notice', level: 3 })
    ).toBeVisible()
    const notice = screen.getByRole('textbox', { name: 'Announcement content' })
    expect(notice).toHaveValue(savedNotice)
    expect(notice).not.toHaveAttribute('rows')
    expect(notice).toHaveClass(
      'field-sizing-content',
      'min-h-[240px]',
      'max-h-[70vh]',
      'overflow-y-auto'
    )
    expect(screen.getByRole('button', { name: 'Save notice' })).toBeVisible()
    await user.click(screen.getByRole('tab', { name: 'Announcement List' }))
    expect(
      screen.getByRole('heading', { name: 'Announcement List', level: 3 })
    ).toBeVisible()
    expect(
      screen.getByRole('button', { name: 'Add Announcement' })
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Save Settings' })).toBeDisabled()
    expect(api.put).not.toHaveBeenCalled()
  })

  it('saving Notice including an empty value preserves the unsaved announcement list and uses only the original Notice key', async () => {
    const user = userEvent.setup()
    await renderSettings('/system-settings/content/announcements')
    const notice = await screen.findByRole('textbox', {
      name: 'Announcement content',
    })
    await user.click(screen.getByRole('tab', { name: 'Announcement List' }))
    await user.click(screen.getAllByRole('button', { name: 'Edit' })[0])
    const dialog = await screen.findByRole('dialog', {
      name: 'Edit Announcement',
    })
    const content = within(dialog).getByRole('textbox', { name: 'Content' })
    await user.clear(content)
    await user.type(content, 'Unsaved list draft')
    await user.click(within(dialog).getByRole('button', { name: 'Update' }))
    await waitFor(() => expect(dialog).not.toBeInTheDocument())
    await user.click(screen.getByRole('tab', { name: 'Site Pop-up Notice' }))
    await user.clear(notice)
    await user.type(notice, '# Updated pop-up notice')
    await user.click(screen.getByRole('button', { name: 'Save notice' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith('/api/option/', {
        key: 'Notice',
        value: '# Updated pop-up notice',
      })
    )
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save notice' })).toBeEnabled()
    )
    await user.click(screen.getByRole('tab', { name: 'Announcement List' }))
    expect(
      screen.getByRole('row', { name: /Unsaved list draft/ })
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Save Settings' })).toBeEnabled()
    expect(
      client
        .getQueryData<SystemOptionsResponse>(['system-options'])
        ?.data.find((option) => option.key === 'console_setting.announcements')
        ?.value
    ).toBe(JSON.stringify([savedAnnouncement]))
    await user.click(screen.getByRole('tab', { name: 'Site Pop-up Notice' }))
    await user.clear(notice)
    await user.click(screen.getByRole('button', { name: 'Save notice' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith('/api/option/', {
        key: 'Notice',
        value: '',
      })
    )
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save notice' })).toBeEnabled()
    )
    expect(notice).toHaveValue('')
    await user.click(screen.getByRole('tab', { name: 'Announcement List' }))
    expect(
      screen.getByRole('row', { name: /Unsaved list draft/ })
    ).toBeVisible()
    expect(api.put).toHaveBeenCalledTimes(2)
  })

  it('saving announcements and their enabled switch preserves the Notice draft and original announcement keys', async () => {
    const user = userEvent.setup()
    await renderSettings('/system-settings/content/announcements')
    const notice = await screen.findByRole('textbox', {
      name: 'Announcement content',
    })
    await user.clear(notice)
    await user.type(notice, '# Unsaved pop-up notice')
    await user.click(screen.getByRole('tab', { name: 'Announcement List' }))
    await user.click(screen.getAllByRole('button', { name: 'Edit' })[0])
    const dialog = await screen.findByRole('dialog', {
      name: 'Edit Announcement',
    })
    const content = within(dialog).getByRole('textbox', { name: 'Content' })
    await user.clear(content)
    await user.type(content, 'Updated list announcement')
    await user.click(within(dialog).getByRole('button', { name: 'Update' }))
    await waitFor(() => expect(dialog).not.toBeInTheDocument())
    await user.click(screen.getByRole('button', { name: 'Save Settings' }))
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith('/api/option/', {
        key: 'console_setting.announcements',
        value: JSON.stringify([
          { ...savedAnnouncement, content: 'Updated list announcement' },
        ]),
      })
    )
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Save Settings' })
      ).toBeDisabled()
    )
    const enabled = screen.getByRole('switch')
    await waitFor(() =>
      expect(enabled).not.toHaveAttribute('aria-disabled', 'true')
    )
    await user.click(enabled)
    await waitFor(() =>
      expect(api.put).toHaveBeenCalledWith('/api/option/', {
        key: 'console_setting.announcements_enabled',
        value: false,
      })
    )
    await waitFor(() => expect(enabled).not.toBeChecked())
    await user.click(screen.getByRole('tab', { name: 'Site Pop-up Notice' }))
    expect(notice).toHaveValue('# Unsaved pop-up notice')
    expect(
      client
        .getQueryData<SystemOptionsResponse>(['system-options'])
        ?.data.find((option) => option.key === 'Notice')?.value
    ).toBe(savedNotice)
    expect(api.put).toHaveBeenCalledTimes(2)
  })

  it('command search points notice administration only to Console Content announcements', async () => {
    const user = userEvent.setup()
    await renderSettings('/system-settings/content/announcements')
    await screen.findByRole('heading', { name: 'Site Pop-up Notice' })
    await user.click(screen.getByRole('button', { name: 'Search' }))
    await user.type(
      screen.getByPlaceholderText('Type a command or search...'),
      'announcements'
    )
    await user.click(
      await screen.findByRole('option', {
        name: 'Console Content Announcements',
      })
    )
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(
      screen.getByRole('heading', { name: 'Site Pop-up Notice' })
    ).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Search' }))
    expect(
      screen.queryByRole('option', { name: 'Site & Branding System Notice' })
    ).not.toBeInTheDocument()
    expect(api.put).not.toHaveBeenCalled()
  })

  it.each([ROLE.USER, ROLE.ADMIN])(
    'role %s cannot use the old site notice bookmark to open either editor',
    async (role) => {
      useAuthStore.getState().auth.setUser({ id: 2, username: 'reader', role })
      const router = await renderSettings('/system-settings/site/notice')
      await waitFor(() => expect(router.state.location.pathname).toBe('/403'))
      expect(
        screen.queryByRole('textbox', { name: 'Announcement content' })
      ).not.toBeInTheDocument()
      expect(api.put).not.toHaveBeenCalled()
    }
  )

  it('other single-editor settings retain their existing page-header suppression', async () => {
    await renderSettings('/system-settings/content/chat')
    expect(
      await screen.findByRole('heading', { name: 'Chat Presets', level: 2 })
    ).toBeVisible()
    expect(
      screen.queryByRole('heading', { name: 'Chat Presets', level: 3 })
    ).not.toBeInTheDocument()
  })

  it('regrouping preserves the Console Content destination list', () => {
    expect(
      getContentSectionNavItems(language.t).map((item) => item.url)
    ).toEqual([
      '/system-settings/content/dashboard',
      '/system-settings/content/announcements',
      '/system-settings/content/api-info',
      '/system-settings/content/faq',
      '/system-settings/content/uptime-kuma',
      '/system-settings/content/chat',
      '/system-settings/content/drawing',
    ])
  })
})
