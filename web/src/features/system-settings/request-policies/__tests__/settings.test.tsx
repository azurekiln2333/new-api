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
  RouterProvider,
} from '@tanstack/react-router'
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { Route as ModelsRoute } from '@/routes/_authenticated/system-settings/models/$section'
import { Route as OperationsRoute } from '@/routes/_authenticated/system-settings/operations/$section'
import { Route as PoliciesRoute } from '@/routes/_authenticated/system-settings/request-policies/$section'
import { Route as PolicyIndexRoute } from '@/routes/_authenticated/system-settings/request-policies/index'
import { Route as SecurityRoute } from '@/routes/_authenticated/system-settings/security/$section'
import { useAuthStore } from '@/stores/auth-store'

import { RequestPolicies } from '..'
import {
  defaultRequestPolicySettings,
  type RequestPolicySettings,
} from '../defaults'

type PolicyBeforeLoad = (context: { params: { section: string } }) => void

const upstreamErrorDefaults = [
  ['upstream_error', 'The upstream provider returned an error.'],
  ['upstream_rejected', 'The upstream provider rejected the request.'],
  [
    'upstream_quota_exhausted',
    'The upstream provider reported a quota restriction.',
  ],
  ['upstream_rate_limit', 'The upstream provider is rate limiting requests.'],
  ['upstream_concurrency', 'The upstream provider is temporarily unavailable.'],
  ['upstream_unavailable', 'The upstream provider is temporarily unavailable.'],
  [
    'upstream_first_byte_timeout',
    'Timed out waiting for the first upstream response body byte.',
  ],
] as const

type UpstreamErrorCategory = (typeof upstreamErrorDefaults)[number][0]

type ExternalApiSettings = {
  RelayApiEnabled: string
  RelayApiDisabledMessage: string
}
let externalApiSettings: ExternalApiSettings
let customRules: Array<Record<string, unknown>>

let queryClient: QueryClient
let settings: RequestPolicySettings
let upstreamErrorOverrides: Partial<Record<UpstreamErrorCategory, string>>
const originalAuth = useAuthStore.getState().auth
const originalLanguage = i18next.resolvedLanguage || i18next.language || 'en'

function policyConfigResponse(
  language = 'en',
  overrides: Partial<
    Record<UpstreamErrorCategory, string>
  > = upstreamErrorOverrides
) {
  return {
    success: true,
    data: {
      options: {
        ...Object.fromEntries(
          Object.entries(settings).map(([key, value]) => [key, String(value)])
        ),
        UpstreamErrorMessages: JSON.stringify(overrides),
        RelayApiEnabled: externalApiSettings.RelayApiEnabled,
        RelayApiDisabledMessage: externalApiSettings.RelayApiDisabledMessage,
      },
      upstream_error_messages: upstreamErrorDefaults.map(
        ([category, defaultMessage]) => {
          const localizedDefault =
            language === 'fr' && category === 'upstream_error'
              ? 'Le fournisseur en amont a renvoyé une erreur.'
              : defaultMessage
          return {
            category,
            default_message: localizedDefault,
            effective_message: overrides[category] ?? localizedDefault,
            overridden: overrides[category] !== undefined,
          }
        }
      ),
      upstream_error_custom_rules: customRules,
      relay_api_enabled: externalApiSettings.RelayApiEnabled === 'true',
      relay_api_disabled_message: externalApiSettings.RelayApiDisabledMessage,
    },
  }
}

function optionsResponse() {
  return {
    success: true,
    data: Object.entries(settings).map(([key, value]) => ({
      key,
      value: String(value),
    })),
  }
}

async function renderPolicies(path: string) {
  const root = createRootRoute()
  const authenticated = createRoute({
    getParentRoute: () => root,
    id: '_authenticated',
  })
  const policyRoute = createRoute({
    getParentRoute: () => authenticated,
    path: '/system-settings/request-policies/$section',
    beforeLoad: PoliciesRoute.options.beforeLoad as PolicyBeforeLoad,
    component: RequestPolicies,
  })
  const routes = [
    policyRoute,
    createRoute({
      getParentRoute: () => authenticated,
      path: '/system-settings/request-policies/',
      beforeLoad: PolicyIndexRoute.options.beforeLoad as () => void,
    }),
    createRoute({
      getParentRoute: () => authenticated,
      path: '/system-settings/models/$section',
      beforeLoad: ModelsRoute.options.beforeLoad as PolicyBeforeLoad,
    }),
    createRoute({
      getParentRoute: () => authenticated,
      path: '/system-settings/security/$section',
      beforeLoad: SecurityRoute.options.beforeLoad as PolicyBeforeLoad,
    }),
    createRoute({
      getParentRoute: () => authenticated,
      path: '/request-processing',
    }),
    createRoute({
      getParentRoute: () => authenticated,
      path: '/system-settings/operations/$section',
      beforeLoad: OperationsRoute.options.beforeLoad as PolicyBeforeLoad,
    }),
  ]
  const router = createRouter({
    routeTree: root.addChildren([authenticated.addChildren(routes)]),
    history: createMemoryHistory({ initialEntries: [path] }),
  })
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await act(() => router.load())
  if (path.endsWith('/system-settings/request-policies/errors')) {
    await screen.findByRole('textbox', {
      name: i18next.t('Message for {{category}}', {
        category: 'upstream_error',
      }),
    })
  }
  if (path.endsWith('/system-settings/request-policies/external-api')) {
    await screen.findByRole('switch', {
      name: i18next.t('External API is open'),
    })
  }
  if (path.endsWith('/system-settings/request-policies/custom-rules')) {
    await screen.findByText(i18next.t('No custom rules yet.'))
  }
  return router
}

beforeEach(async () => {
  await i18next.changeLanguage('en')
  vi.spyOn(window, 'scrollTo').mockImplementation(() => undefined)
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  settings = {
    ...defaultRequestPolicySettings,
    RetryTimes: 2,
    AutomaticRetryStatusCodes: '429,500-503',
    AutomaticDisableChannelEnabled: true,
    AutomaticEnableChannelEnabled: true,
    'monitor_setting.auto_test_channel_enabled': true,
    'channel_affinity_setting.rules': JSON.stringify([
      {
        name: 'Existing session rule',
        model_regex: ['gpt-.*'],
        path_regex: ['/v1/chat/completions'],
        key_sources: [{ type: 'request_header', key: 'X-Session-ID' }],
        ttl_seconds: 600,
        skip_retry_on_failure: true,
        include_using_group: true,
        include_model_name: false,
        include_rule_name: true,
        param_override_template: { temperature: 0 },
      },
    ]),
  }
  upstreamErrorOverrides = {}
  externalApiSettings = {
    RelayApiEnabled: 'true',
    RelayApiDisabledMessage: '',
  }
  customRules = []
  useAuthStore.setState({
    auth: {
      ...originalAuth,
      user: { id: 1, username: 'root', role: ROLE.SUPER_ADMIN },
    },
  })
  vi.spyOn(api, 'patch').mockImplementation(async (_url, body) => {
    const payload = body as { options: Record<string, string> }
    if (payload.options.UpstreamErrorMessages !== undefined) {
      upstreamErrorOverrides = JSON.parse(payload.options.UpstreamErrorMessages)
    }
    if (payload.options.RelayApiEnabled !== undefined) {
      externalApiSettings.RelayApiEnabled = payload.options.RelayApiEnabled
    }
    if (payload.options.RelayApiDisabledMessage !== undefined) {
      externalApiSettings.RelayApiDisabledMessage =
        payload.options.RelayApiDisabledMessage
    }
    if (payload.options.UpstreamErrorCustomRules !== undefined) {
      customRules = JSON.parse(payload.options.UpstreamErrorCustomRules)
    }
    return { data: policyConfigResponse() }
  })
  vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/option/') return { data: optionsResponse() }
    if (url === '/api/option/request_policy') {
      const headers = config?.headers as Record<string, string> | undefined
      return {
        data: policyConfigResponse(headers?.['Accept-Language'] ?? 'en'),
      }
    }
    return {
      data: {
        success: true,
        data: {
          enabled: false,
          total: 0,
          unknown: 0,
          by_rule_name: {},
          cache_capacity: 100000,
          cache_algo: 'lru',
        },
      },
    }
  })
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
})

afterEach(async () => {
  cleanup()
  queryClient.clear()
  await i18next.changeLanguage(originalLanguage)
  useAuthStore.setState({ auth: originalAuth })
})

function upstreamMessageField(category: UpstreamErrorCategory) {
  return screen.getByRole('textbox', {
    name: i18next.t('Message for {{category}}', { category }),
  }) as HTMLTextAreaElement
}

type EditorIdentityChange = 'identity' | 'session' | 'language'

async function changeEditorIdentity(
  identityChange: EditorIdentityChange
): Promise<void> {
  await act(async () => {
    if (identityChange === 'language') {
      await i18next.changeLanguage('fr')
      return
    }
    const auth = useAuthStore.getState().auth
    useAuthStore.setState({
      auth: {
        ...auth,
        ...(identityChange === 'identity'
          ? {
              user: {
                id: 2,
                username: 'second-admin',
                role: ROLE.SUPER_ADMIN,
              },
            }
          : {
              session: {
                sid: 'replacement-editor-session',
                current: true,
                login_method: 'password',
                ip: '',
                user_agent: '',
                created_at: 0,
                last_active_at: 0,
                expires_at: 4102444800,
              },
            }),
      },
    })
  })
}

describe('request policy settings', () => {
  it('upstream error editing starts with populated defaults and previews safe JSON, SSE, and WebSocket examples', async () => {
    await renderPolicies('/system-settings/request-policies/errors')
    for (const [category, defaultMessage] of upstreamErrorDefaults) {
      expect(upstreamMessageField(category)).toHaveValue(defaultMessage)
    }
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()

    await userEvent.click(
      screen.getByRole('button', { name: 'Preview upstream_error' })
    )
    expect(await screen.findByText(/HTTP\/1\.1 429/)).toBeVisible()
    expect(screen.getByText('JSON example')).toBeVisible()
    expect(screen.getByText('SSE example')).toBeVisible()
    const ssePreview = screen.getByText(/^data: /, { selector: 'pre' })
    expect(ssePreview.textContent).toBe(
      'data: {"error":{"message":"The upstream provider returned an error."},"upstream_status":429}\n\ndata: [DONE]\n\n'
    )
    expect(ssePreview.textContent).not.toContain('event: error')
    expect(screen.getByText('WebSocket example')).toBeVisible()
    expect(
      screen.getByText(
        'For streams and WebSockets, headers already sent stay unchanged.'
      )
    ).toBeVisible()
    expect(api.patch).not.toHaveBeenCalled()
  })

  it('messages longer than 1024 characters block saving with field feedback', async () => {
    await renderPolicies('/system-settings/request-policies/errors')
    const message = upstreamMessageField('upstream_error')
    fireEvent.change(message, { target: { value: 'x'.repeat(1025) } })

    expect(message).toHaveAttribute('aria-invalid', 'true')
    expect(
      screen.getByText('Use at most 1024 characters for each error message.')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
    expect(api.patch).not.toHaveBeenCalled()
  })

  it('a viewer can read upstream error defaults but cannot edit or save them', async () => {
    useAuthStore.setState({
      auth: {
        ...originalAuth,
        user: { id: 2, username: 'viewer', role: ROLE.USER },
      },
    })
    await renderPolicies('/system-settings/request-policies/errors')
    expect(upstreamMessageField('upstream_error')).toHaveValue(
      'The upstream provider returned an error.'
    )
    expect(upstreamMessageField('upstream_error')).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Restore defaults' })
    ).toBeDisabled()
    expect(api.patch).not.toHaveBeenCalled()
  })

  it('saving an upstream error override survives reloading the editor', async () => {
    await renderPolicies('/system-settings/request-policies/errors')
    const message = upstreamMessageField('upstream_error')
    fireEvent.change(message, { target: { value: 'A safe custom message.' } })
    await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))

    await waitFor(() =>
      expect(api.patch).toHaveBeenCalledExactlyOnceWith(
        '/api/option/request_policy',
        {
          options: {
            UpstreamErrorMessages: JSON.stringify({
              upstream_error: 'A safe custom message.',
            }),
          },
        },
        expect.objectContaining({
          headers: expect.objectContaining({
            'Accept-Language': expect.any(String),
          }),
        })
      )
    )
    expect(message).toHaveValue('A safe custom message.')

    cleanup()
    queryClient.clear()
    await renderPolicies('/system-settings/request-policies/errors')
    expect(upstreamMessageField('upstream_error')).toHaveValue(
      'A safe custom message.'
    )
  })

  it('restoring upstream defaults saves an empty override map', async () => {
    upstreamErrorOverrides = { upstream_error: 'Saved custom message.' }
    await renderPolicies('/system-settings/request-policies/errors')
    expect(upstreamMessageField('upstream_error')).toHaveValue(
      'Saved custom message.'
    )

    await userEvent.click(
      await screen.findByRole('button', { name: 'Restore defaults' })
    )
    expect(upstreamMessageField('upstream_error')).toHaveValue(
      'The upstream provider returned an error.'
    )
    await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(api.patch).toHaveBeenCalledWith(
        '/api/option/request_policy',
        { options: { UpstreamErrorMessages: '{}' } },
        expect.anything()
      )
    )

    cleanup()
    queryClient.clear()
    await renderPolicies('/system-settings/request-policies/errors')
    expect(upstreamMessageField('upstream_error')).toHaveValue(
      'The upstream provider returned an error.'
    )
    await act(async () => {
      await i18next.changeLanguage('fr')
    })
    await waitFor(() =>
      expect(upstreamMessageField('upstream_error')).toHaveValue(
        'Le fournisseur en amont a renvoyé une erreur.'
      )
    )
  })

  it('a failed upstream error save keeps the edited text for retry', async () => {
    vi.mocked(api.patch).mockResolvedValueOnce({
      data: { success: false, message: 'Save rejected' },
    })
    await renderPolicies('/system-settings/request-policies/errors')
    const message = upstreamMessageField('upstream_error')
    fireEvent.change(message, { target: { value: 'Retry this save.' } })
    await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))

    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Failed to save upstream error messages. Your draft is unchanged.'
    )
    expect(message).toHaveValue('Retry this save.')
    await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(2))
  })

  it.each([
    ['identity', 'reject'],
    ['session', 'reject'],
    ['language', 'resolve'],
    ['language', 'reject'],
  ] as const)(
    'a %s change isolates the current editor from an older %s save',
    async (identityChange, outcome) => {
      let resolveSave!: (value: {
        data: ReturnType<typeof policyConfigResponse>
      }) => void
      let rejectSave!: (error: Error) => void
      const pendingSave = new Promise<{
        data: ReturnType<typeof policyConfigResponse>
      }>((resolve, reject) => {
        resolveSave = resolve
        rejectSave = reject
      })
      vi.mocked(api.patch).mockImplementationOnce(() => pendingSave)
      await renderPolicies('/system-settings/request-policies/errors')
      fireEvent.change(upstreamMessageField('upstream_error'), {
        target: { value: 'Message submitted by the previous editor.' },
      })
      await userEvent.click(
        screen.getByRole('button', { name: 'Save Changes' })
      )
      await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(1))
      expect(upstreamMessageField('upstream_error')).toBeDisabled()

      await changeEditorIdentity(identityChange)
      let currentEditorValue =
        identityChange === 'language'
          ? 'Message submitted by the previous editor.'
          : 'The upstream provider returned an error.'
      await waitFor(() =>
        expect(upstreamMessageField('upstream_error')).toHaveValue(
          currentEditorValue
        )
      )
      expect(upstreamMessageField('upstream_error')).toBeEnabled()

      if (outcome === 'resolve') {
        currentEditorValue = 'Message from the current editor.'
        fireEvent.change(upstreamMessageField('upstream_error'), {
          target: { value: currentEditorValue },
        })
        expect(upstreamMessageField('upstream_error')).toHaveValue(
          currentEditorValue
        )
        expect(
          screen.getByRole('button', { name: i18next.t('Save Changes') })
        ).toBeEnabled()
      }

      await act(async () => {
        if (outcome === 'reject') {
          // Reject before editing the current editor, which would reset the
          // shared mutation observer and hide a stale error.
          rejectSave(new Error('The earlier save was rejected'))
          await pendingSave.catch(() => undefined)
          return
        }
        resolveSave({
          data: policyConfigResponse('en', {
            upstream_error: 'Message submitted by the previous editor.',
          }),
        })
        await pendingSave
      })
      await waitFor(() => expect(queryClient.isMutating()).toBe(0))
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
      expect(upstreamMessageField('upstream_error')).toBeEnabled()
      expect(upstreamMessageField('upstream_error')).toHaveValue(
        currentEditorValue
      )

      if (outcome === 'reject') {
        fireEvent.change(upstreamMessageField('upstream_error'), {
          target: { value: 'Message from the current editor.' },
        })
      }
      expect(upstreamMessageField('upstream_error')).toHaveValue(
        'Message from the current editor.'
      )
      const save = screen.getByRole('button', {
        name: i18next.t('Save Changes'),
      })
      expect(save).toBeEnabled()
      await userEvent.click(save)
      await waitFor(() =>
        expect(api.patch).toHaveBeenLastCalledWith(
          '/api/option/request_policy',
          {
            options: {
              UpstreamErrorMessages:
                '{"upstream_error":"Message from the current editor."}',
            },
          },
          {
            headers: {
              'Accept-Language': identityChange === 'language' ? 'fr' : 'en',
            },
          }
        )
      )
    }
  )

  it.each(['identity', 'session', 'language'] as const)(
    'a %s change hides an already-failed save before any new edit',
    async (identityChange) => {
      vi.mocked(api.patch).mockResolvedValueOnce({
        data: { success: false, message: 'Save rejected' },
      })
      await renderPolicies('/system-settings/request-policies/errors')
      fireEvent.change(upstreamMessageField('upstream_error'), {
        target: { value: 'Literal draft from the previous editor.' },
      })
      await userEvent.click(
        screen.getByRole('button', { name: 'Save Changes' })
      )

      expect(await screen.findByRole('alert')).toHaveTextContent(
        'Failed to save upstream error messages. Your draft is unchanged.'
      )
      expect(upstreamMessageField('upstream_error')).toHaveValue(
        'Literal draft from the previous editor.'
      )

      await changeEditorIdentity(identityChange)
      const currentEditorValue =
        identityChange === 'language'
          ? 'Literal draft from the previous editor.'
          : 'The upstream provider returned an error.'
      await waitFor(() =>
        expect(upstreamMessageField('upstream_error')).toHaveValue(
          currentEditorValue
        )
      )
      expect(upstreamMessageField('upstream_error')).toBeEnabled()
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    }
  )

  it('default error messages follow a language change without pinning the old text', async () => {
    await renderPolicies('/system-settings/request-policies/errors')
    expect(upstreamMessageField('upstream_error')).toHaveValue(
      'The upstream provider returned an error.'
    )

    await act(async () => {
      await i18next.changeLanguage('fr')
    })
    await waitFor(() =>
      expect(upstreamMessageField('upstream_error')).toHaveValue(
        'Le fournisseur en amont a renvoyé une erreur.'
      )
    )
    expect(api.get).toHaveBeenCalledWith(
      '/api/option/request_policy',
      expect.objectContaining({
        headers: expect.objectContaining({ 'Accept-Language': 'fr' }),
      })
    )
    expect(api.patch).not.toHaveBeenCalled()
  })

  it.each([
    ['retry', 'Save Changes'],
    ['health', 'Save Changes'],
    ['affinity', 'Save Changes'],
  ])(
    'opening %s and saving unchanged values does not write options',
    async (section, saveLabel) => {
      await renderPolicies(`/system-settings/request-policies/${section}`)
      const save = await screen.findByRole('button', { name: saveLabel })
      expect(api.put).not.toHaveBeenCalled()
      await userEvent.click(save)
      await waitFor(() => expect(save).toBeEnabled())
      expect(api.put).not.toHaveBeenCalled()
    }
  )

  it.each([
    [
      'health',
      'Channel test concurrency',
      '4',
      'monitor_setting.channel_test_concurrency',
      4,
    ],
  ])(
    'saving a changed %s field writes only that original option key',
    async (section, label, input, key, value) => {
      await renderPolicies(`/system-settings/request-policies/${section}`)
      fireEvent.change(await screen.findByRole('spinbutton', { name: label }), {
        target: { value: input },
      })
      await userEvent.click(
        screen.getByRole('button', { name: 'Save Changes' })
      )
      await waitFor(() =>
        expect(api.patch).toHaveBeenCalledExactlyOnceWith(
          '/api/option/request_policy',
          { options: { [key]: String(value) } },
          { headers: { 'Accept-Language': 'en' } }
        )
      )
    }
  )

  it('invalid retry status ranges show validation and do not write options', async () => {
    await renderPolicies('/system-settings/request-policies/retry')
    const codes = await screen.findByRole('textbox', {
      name: 'Auto-retry status codes',
    })
    expect(codes).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Advanced settings' })
    ).not.toBeInTheDocument()
    fireEvent.change(codes, { target: { value: '599-500' } })
    await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
    expect(codes).toHaveAttribute('aria-invalid', 'true')
    expect(api.put).not.toHaveBeenCalled()
  })

  it('a rejected save keeps the edited retry value and allows another save', async () => {
    vi.mocked(api.patch).mockResolvedValue({
      data: { success: false, message: 'Save rejected' },
    })
    await renderPolicies('/system-settings/request-policies/retry')
    const retries = await screen.findByRole('spinbutton', {
      name: 'Maximum retries',
    })
    fireEvent.change(retries, { target: { value: '4' } })
    await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save Changes' })).toBeEnabled()
    )
    expect(retries).toHaveValue(4)
    await userEvent.click(screen.getByRole('button', { name: 'Save Changes' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(2))
  })

  it('failed initial loading shows a retry action instead of editable fallback values', async () => {
    vi.mocked(api.get).mockRejectedValueOnce(new Error('Unavailable'))
    await renderPolicies('/system-settings/request-policies/retry')
    expect(await screen.findByText('Failed to load settings')).toBeVisible()
    expect(screen.queryByRole('spinbutton')).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(
      await screen.findByRole('spinbutton', {
        name: 'Maximum retries',
      })
    ).toHaveValue(2)
    expect(api.put).not.toHaveBeenCalled()
  })

  it('turning scheduled checks off explains recovery without changing the recovery setting', async () => {
    await renderPolicies('/system-settings/request-policies/health')
    await userEvent.click(
      await screen.findByRole('switch', { name: 'Scheduled channel tests' })
    )
    expect(
      screen.getByText(
        'Scheduled recovery is off. Bulk channel tests can still re-enable automatically disabled channels.'
      )
    ).toBeVisible()
    expect(
      screen.getByRole('switch', { name: 'Re-enable on success' })
    ).toBeChecked()
    expect(api.put).not.toHaveBeenCalled()
  })

  it('channel health warns and links to the external API settings while the external API is off', async () => {
    externalApiSettings.RelayApiEnabled = 'false'
    await renderPolicies('/system-settings/request-policies/health')
    const warning = await screen.findByText(
      'The external API is turned off, so these channel health rules are not applied to external requests.'
    )
    expect(warning).toBeVisible()
    const link = screen.getByRole('link', { name: 'External API settings' })
    expect(link).toHaveAttribute(
      'href',
      '/system-settings/request-policies/external-api'
    )
    expect(api.put).not.toHaveBeenCalled()
  })

  it('channel health hides the external API warning while the external API is on', async () => {
    await renderPolicies('/system-settings/request-policies/health')
    await screen.findByRole('switch', { name: 'Scheduled channel tests' })
    expect(
      screen.queryByText(
        'The external API is turned off, so these channel health rules are not applied to external requests.'
      )
    ).not.toBeInTheDocument()
  })

  it('the affinity cache section opens with the keyboard and keeps the existing values', async () => {
    await renderPolicies('/system-settings/request-policies/affinity')
    const toggle = await screen.findByRole('button', {
      name: 'Affinity cache settings',
    })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    toggle.focus()
    await userEvent.keyboard('{Enter}')
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(
      screen.getByRole('spinbutton', { name: 'Maximum cached sessions' })
    ).toHaveValue(100000)
    expect(
      screen.getByRole('spinbutton', {
        name: 'Default session lifetime (seconds)',
      })
    ).toHaveValue(3600)
    expect(api.put).not.toHaveBeenCalled()
  })

  it.each([
    '/system-settings/security/sensitive-words',
    '/system-settings/request-policies/filtering',
  ])(
    '%s opens request processing, where sensitive words live now',
    async (path) => {
      const router = await renderPolicies(path)
      await waitFor(() =>
        expect(router.state.location.pathname).toBe('/request-processing')
      )
    }
  )

  it('external API switch saves the enabled flag only after confirming a turn-off', async () => {
    await renderPolicies('/system-settings/request-policies/external-api')
    const toggle = screen.getByRole('switch', {
      name: 'External API is open',
    })
    expect(toggle).toBeChecked()
    expect(screen.getByText('External API is open')).toBeVisible()

    await userEvent.click(toggle)
    expect(await screen.findByText('Turn off the external API?')).toBeVisible()
    expect(api.patch).not.toHaveBeenCalled()

    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(toggle).toBeChecked()
    expect(api.patch).not.toHaveBeenCalled()

    await userEvent.click(toggle)
    await userEvent.click(
      await screen.findByRole('button', { name: 'Turn off' })
    )
    await waitFor(() =>
      expect(api.patch).toHaveBeenCalledExactlyOnceWith(
        '/api/option/request_policy',
        { options: { RelayApiEnabled: 'false' } },
        { headers: { 'Accept-Language': 'en' } }
      )
    )
    expect(await screen.findByText('External API is turned off')).toBeVisible()

    await userEvent.click(toggle)
    await waitFor(() =>
      expect(api.patch).toHaveBeenLastCalledWith(
        '/api/option/request_policy',
        { options: { RelayApiEnabled: 'true' } },
        { headers: { 'Accept-Language': 'en' } }
      )
    )
    expect(await screen.findByText('External API is open')).toBeVisible()
  })

  it('external API disabled message saves the trimmed custom text', async () => {
    await renderPolicies('/system-settings/request-policies/external-api')
    const message = screen.getByRole('textbox', {
      name: 'Message shown when the external API is turned off',
    })
    const saveButton = screen.getByRole('button', { name: 'Save Changes' })
    expect(saveButton).toBeDisabled()
    fireEvent.change(message, { target: { value: '  Maintenance window  ' } })
    expect(saveButton).toBeEnabled()
    await userEvent.click(saveButton)
    await waitFor(() =>
      expect(api.patch).toHaveBeenCalledExactlyOnceWith(
        '/api/option/request_policy',
        { options: { RelayApiDisabledMessage: 'Maintenance window' } },
        { headers: { 'Accept-Language': 'en' } }
      )
    )
  })

  it('external API controls are read-only for a non-root administrator', async () => {
    useAuthStore.setState({
      auth: {
        ...originalAuth,
        user: { id: 2, username: 'admin', role: ROLE.ADMIN },
      },
    })
    await renderPolicies('/system-settings/request-policies/external-api')
    expect(
      screen.getByRole('switch', { name: 'External API is open' })
    ).toHaveAttribute('data-disabled', '')
    expect(
      screen.getByRole('textbox', {
        name: 'Message shown when the external API is turned off',
      })
    ).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Save Changes' })).toBeDisabled()
  })

  it.each([
    ['/system-settings/models/channel-affinity', 'routing'],
    ['/system-settings/models/routing-reliability', 'routing'],
    ['/system-settings/operations/monitoring', 'health'],
    ['/system-settings/request-policies/', 'routing'],
    ['/system-settings/request-policies/unknown', 'routing'],
  ])('%s opens the corresponding policy page', async (path, section) => {
    const router = await renderPolicies(path)
    await waitFor(() =>
      expect(router.state.location.pathname).toBe(
        `/system-settings/request-policies/${section}`
      )
    )
    expect(api.put).not.toHaveBeenCalled()
  })

  it('adds the 100-round preset rule and persists custom rules', async () => {
    await renderPolicies('/system-settings/request-policies/custom-rules')
    expect(screen.getByText('No custom rules yet.')).toBeVisible()
    await userEvent.click(
      screen.getByRole('button', { name: 'Fill 100-round preset' })
    )
    await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(1))
    const body = vi.mocked(api.patch).mock.calls[0][1] as {
      options: Record<string, string>
    }
    const saved = JSON.parse(body.options.UpstreamErrorCustomRules)
    expect(saved).toHaveLength(1)
    expect(saved[0]).toMatchObject({
      name: 'Turn limit',
      enabled: true,
      match_status_codes: '400',
      match_type: 'contains',
      match_pattern: 'reached 100 model turns',
      response_status: 429,
      response_code: 'conversation_turn_limit',
      skip_retry: true,
      skip_auto_disable: true,
    })
    expect(await screen.findByText('Turn limit')).toBeVisible()
    expect(screen.getByText(/conversation_turn_limit/)).toBeVisible()
  })

  it('adds and deletes a rule through the rule dialog', async () => {
    await renderPolicies('/system-settings/request-policies/custom-rules')
    await userEvent.click(screen.getByRole('button', { name: 'Add rule' }))
    fireEvent.change(screen.getByLabelText('Name'), {
      target: { value: 'Custom limit' },
    })
    fireEvent.change(screen.getByLabelText('Match pattern'), {
      target: { value: 'too many turns' },
    })
    fireEvent.change(screen.getByLabelText('Response message'), {
      target: { value: 'Slow down' },
    })
    fireEvent.change(screen.getByLabelText('Channel IDs'), {
      target: { value: '89, 90' },
    })
    await userEvent.click(
      screen.getAllByRole('button', { name: 'Save Changes' })[0]
    )
    await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(1))
    const body = vi.mocked(api.patch).mock.calls[0][1] as {
      options: Record<string, string>
    }
    const saved = JSON.parse(body.options.UpstreamErrorCustomRules)
    expect(saved[0]).toMatchObject({
      name: 'Custom limit',
      match_pattern: 'too many turns',
      response_message: 'Slow down',
      channel_ids: [89, 90],
      enabled: true,
    })
    expect(await screen.findByText('Custom limit')).toBeVisible()
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(api.patch).toHaveBeenCalledTimes(2))
    expect(screen.getByText('No custom rules yet.')).toBeVisible()
  })

  it('custom rules are read-only for a non-root administrator', async () => {
    useAuthStore.setState({
      auth: {
        ...originalAuth,
        user: { id: 2, username: 'admin', role: ROLE.ADMIN },
      },
    })
    await renderPolicies('/system-settings/request-policies/custom-rules')
    expect(
      screen.queryByRole('button', { name: 'Add rule' })
    ).not.toBeInTheDocument()
  })
})
