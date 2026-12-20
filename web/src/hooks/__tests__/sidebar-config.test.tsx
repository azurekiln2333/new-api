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
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { NavGroup } from '@/components/layout/components/nav-group'
import { checkIsActive } from '@/components/layout/lib/url-utils'
import type { NavGroup as SidebarNavGroup } from '@/components/layout/types'
import { SidebarProvider } from '@/components/ui/sidebar'
import { invalidateModelPricing } from '@/features/model-pricing/api'
import {
  parseSidebarModulesAdmin,
  serializeSidebarModulesAdmin,
} from '@/features/system-settings/maintenance/config'
import { SidebarModulesSection } from '@/features/system-settings/maintenance/sidebar-modules-section'
import {
  MODEL_PRICING_ISSUES_QUERY_KEY,
  type ModelPricingIssue,
} from '@/features/system-settings/models/pricing-issues'
import { api } from '@/lib/api'
import {
  isLegacySidebarModuleEnabled,
  isSidebarModuleEnabled,
} from '@/lib/nav-modules'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { useSidebarConfig } from '../use-sidebar-config'
import { useSidebarData } from '../use-sidebar-data'
import { useSidebarView } from '../use-sidebar-view'

beforeEach(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useAuthStore.getState().auth.reset()
})

// seniorAdminPermissions mirrors the capability matrix the server returns for
// the Senior Admin tier (role 90 / legacy 10): the preset the sidebar gates on.
function seniorAdminPermissions() {
  return {
    admin_permissions: {
      account_key: { read: true, write: true },
      api_token: { read: true, write: true },
      audit: { read: true, export: true },
      channel: {
        read: true,
        operate: true,
        write: true,
        sensitive_write: true,
        delete: true,
      },
      content: { read: true, write: true },
      instance: { read: true, write: true },
      invitation: { read: true, write: true },
      log: { read: true },
      model: { read: true, write: true },
      ops: {
        dashboard: true,
        system_logs: true,
        alert_rules: true,
        reports: true,
      },
      pricing: { read: true, write: true },
      redemption: { read: true, write: true },
      request_plugin: { read: true, write: true },
      subscription: { read: true, write: true },
      task_plugin: { read: true, bind: true },
      upstream_account: {
        read: true,
        operate: true,
        write: true,
        sensitive_write: true,
        delete: true,
      },
      user_admin: { read: true, operate: true, quota: true },
    },
  }
}

function sidebarFor(
  admin?: object,
  user?: object,
  canConfigure = true,
  role: number = ROLE.USER
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  client.setQueryData(['status'], {
    SidebarModulesAdmin: admin ? JSON.stringify(admin) : '',
    chats: [{ Desktop: 'client://open' }, { Web: 'https://chat.example.test' }],
  })
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'alice',
    role,
    permissions: {
      ...seniorAdminPermissions(),
      sidebar_settings: canConfigure,
    },
    sidebar_modules: user ? JSON.stringify(user) : '',
  })
  function Wrapper(props: { children: ReactNode }) {
    return (
      <QueryClientProvider client={client}>
        {props.children}
      </QueryClientProvider>
    )
  }
  const result = renderHook(
    () => useSidebarConfig(useSidebarData().navGroups),
    { wrapper: Wrapper }
  )
  return result
}

function logItems(groups: SidebarNavGroup[]) {
  return (
    groups
      .find((group) => group.id === 'general')
      ?.items.find((item) => item.title === 'Logs')?.items ?? []
  )
}

function codeItems(groups: SidebarNavGroup[]) {
  return (
    groups
      .find((group) => group.id === 'admin')
      ?.items.find((item) => item.title === 'Codes')?.items ?? []
  )
}

async function renderSidebarMenu(
  groupId: string,
  path: string,
  role: number,
  collapsed = false,
  adminConfig?: object
) {
  vi.stubGlobal('scrollTo', vi.fn())
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  })
  client.setQueryData(['status'], {
    SidebarModulesAdmin: adminConfig ? JSON.stringify(adminConfig) : '',
  })
  client.setQueryData(MODEL_PRICING_ISSUES_QUERY_KEY, [])
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: 'alice',
    role,
    permissions: seniorAdminPermissions(),
  })
  function Navigation() {
    const { navGroups } = useSidebarView()
    const group = navGroups.find((group) => group.id === groupId)
    return group ? <NavGroup {...group} /> : null
  }
  const root = createRootRoute({ component: Navigation })
  const route = createRoute({ getParentRoute: () => root, path: '$' })
  const router = createRouter({
    routeTree: root.addChildren([route]),
    history: createMemoryHistory({ initialEntries: [path] }),
  })
  await router.load()
  const view = render(
    <QueryClientProvider client={client}>
      <SidebarProvider defaultOpen={!collapsed}>
        <RouterProvider router={router} />
      </SidebarProvider>
    </QueryClientProvider>
  )
  return {
    router,
    cleanup: () => {
      view.unmount()
      client.clear()
    },
  }
}

describe('models sidebar navigation', () => {
  it('opens Model routing from the Models sidebar entry', async () => {
    const user = userEvent.setup()
    const view = await renderSidebarMenu(
      'admin',
      '/dashboard/overview',
      ROLE.ADMIN
    )
    try {
      const models = screen.getByRole('link', { name: 'Models' })
      expect(models).toHaveAttribute('href', '/models/routing')
      await user.click(models)
      await waitFor(() =>
        expect(view.router.state.location.pathname).toBe('/models/routing')
      )
      expect(models).toHaveAttribute('data-active')
    } finally {
      view.cleanup()
    }
  })

  it.each([
    [{ admin: { models: false } }, undefined],
    [undefined, { admin: { models: false } }],
  ])('keeps the Models module toggle effective (%j, %j)', (admin, user) => {
    const { result } = sidebarFor(admin, user)
    expect(
      result.current
        .flatMap((group) => group.items)
        .some((item) => item.title === 'Models')
    ).toBe(false)
  })
})

describe('general and service status navigation', () => {
  it('places Playground in General, promotes flat Service status links, and omits Access configuration', () => {
    const { result } = sidebarFor(undefined, undefined, true, ROLE.ADMIN)
    const general = result.current.find((group) => group.id === 'general')
    const serviceStatus = result.current.find(
      (group) => group.id === 'service-status'
    )
    expect(general).toMatchObject({ title: 'General' })
    expect(general?.items).toContainEqual(
      expect.objectContaining({ title: 'Playground', url: '/playground' })
    )
    expect(serviceStatus).toMatchObject({ title: 'Service status' })
    expect(serviceStatus?.items).toMatchObject([
      { title: 'Official status', url: '/service-status' },
      { title: 'Channel fingerprint', url: '/service-status/fingerprint' },
    ])
    expect(serviceStatus?.items.every((item) => !item.items)).toBe(true)
    expect(
      result.current
        .flatMap((group) => group.items)
        .some((item) => 'url' in item && item.url === '/access')
    ).toBe(false)
    expect(result.current.some((group) => group.id === 'chat')).toBe(false)
  })

  it.each([
    [{ chat: { enabled: false, playground: true } }, undefined],
    [undefined, { chat: { enabled: false, playground: true } }],
  ])(
    'keeps Playground visible when a legacy chat section is disabled (%j, %j)',
    (admin, user) => {
      const { result } = sidebarFor(admin, user)
      expect(
        result.current
          .find((group) => group.id === 'general')
          ?.items.some((item) => 'url' in item && item.url === '/playground')
      ).toBe(true)
    }
  )

  it.each([
    [{ chat: { playground: false } }, undefined],
    [undefined, { chat: { playground: false } }],
  ])(
    'preserves a legacy per-Playground disable flag (%j, %j)',
    (admin, user) => {
      const { result } = sidebarFor(admin, user)
      expect(
        result.current
          .find((group) => group.id === 'general')
          ?.items.some((item) => 'url' in item && item.url === '/playground')
      ).toBe(false)
    }
  )

  it('migrates legacy Sidebar Modules while retaining hidden direct-route policy', () => {
    const config = parseSidebarModulesAdmin(
      JSON.stringify({
        chat: { enabled: false, playground: true, chat: false },
        console: {
          enabled: true,
          detail: false,
          token: true,
          'service-status': false,
          log: true,
        },
      })
    )
    expect(config.chat).toEqual({ enabled: false, chat: false })
    expect(config.general).toMatchObject({
      enabled: true,
      playground: true,
      // The saved console switches still gate the moved dashboard entry.
      dashboard: false,
      token: true,
    })
    expect(config.console).toMatchObject({
      enabled: true,
      log: true,
    })
    expect(config.console).not.toHaveProperty('detail')
    expect(config.console).not.toHaveProperty('token')
    expect(config.console).not.toHaveProperty('service-status')
    expect(config['service-status']).toMatchObject({
      enabled: false,
      official: true,
      fingerprint: true,
    })
  })

  it.each([
    [{ console: { enabled: true, 'service-status': false } }, undefined],
    [undefined, { console: { enabled: true, 'service-status': false } }],
    [{ console: { enabled: false } }, undefined],
    [undefined, { console: { enabled: false } }],
  ])(
    'keeps Service status independently configurable (%j, %j)',
    (admin, user) => {
      const { result } = sidebarFor(admin, user)
      expect(
        result.current.some((group) => group.id === 'service-status')
      ).toBe(false)
    }
  )
  it('Sidebar Modules controls omit the removed Chat switch and expose the retained Service status switch', () => {
    const client = new QueryClient({
      defaultOptions: { mutations: { retry: false } },
    })
    const config = parseSidebarModulesAdmin(
      JSON.stringify({
        chat: { enabled: false, playground: true, chat: false },
        console: { enabled: true, 'service-status': false },
      })
    )
    const view = render(
      <QueryClientProvider client={client}>
        <SidebarModulesSection
          config={config}
          initialSerialized={serializeSidebarModulesAdmin(config)}
        />
      </QueryClientProvider>
    )
    try {
      expect(screen.queryByRole('switch', { name: 'Chat' })).toBeNull()
      expect(screen.getByRole('switch', { name: 'Playground' })).toBeChecked()
      expect(
        screen.getByRole('switch', { name: 'Service status' })
      ).not.toBeChecked()
    } finally {
      view.unmount()
      client.clear()
    }
  })

  it('a canonical Playground switch overrides its migrated legacy value and remains an AND gate', () => {
    const config = parseSidebarModulesAdmin(
      JSON.stringify({
        chat: { enabled: false, playground: false, chat: true },
        general: { enabled: true, playground: true },
      })
    )
    const { result } = sidebarFor(config, {
      general: { enabled: true, playground: false },
    })
    expect(config.general.playground).toBe(true)
    expect(config.chat).toEqual({ enabled: false, chat: true })
    expect(
      result.current
        .find((group) => group.id === 'general')
        ?.items.some((item) => 'url' in item && item.url === '/playground')
    ).toBe(false)
  })

  it('keeps the retired Access configuration direct route behind its saved switch', () => {
    vi.stubGlobal('localStorage', {
      getItem: () =>
        JSON.stringify({
          SidebarModulesAdmin: JSON.stringify({
            chat: { enabled: false, playground: true, chat: true },
          }),
        }),
      setItem: () => undefined,
      removeItem: () => undefined,
    })
    expect(isLegacySidebarModuleEnabled('chat', 'chat')).toBe(false)

    vi.stubGlobal('localStorage', {
      getItem: () =>
        JSON.stringify({
          SidebarModulesAdmin: JSON.stringify({
            chat: { enabled: true, playground: false, chat: true },
          }),
        }),
      setItem: () => undefined,
      removeItem: () => undefined,
    })
    expect(isLegacySidebarModuleEnabled('chat', 'chat')).toBe(true)
  })

  it.each([
    {
      legacyChat: { enabled: false, chat: true },
      savedStatus: { console: { enabled: true, 'service-status': false } },
      expected: { enabled: true, official: true, fingerprint: true },
    },
    {
      legacyChat: { enabled: true, chat: false },
      savedStatus: { console: { enabled: true, 'service-status': false } },
      expected: { enabled: true, official: true, fingerprint: true },
    },
    {
      legacyChat: { enabled: true, chat: false },
      savedStatus: { 'service-status': { enabled: false, official: false } },
      expected: { enabled: true, official: false, fingerprint: true },
    },
    {
      legacyChat: { enabled: false, chat: true },
      savedStatus: { 'service-status': { enabled: false, fingerprint: false } },
      expected: { enabled: true, official: true, fingerprint: false },
    },
  ])(
    'reenabling Service status defaults only missing children and preserves the retired Access denial (%j)',
    async ({ legacyChat, savedStatus, expected }) => {
      const user = userEvent.setup()
      const put = vi.spyOn(api, 'put').mockResolvedValue({
        data: { success: true },
      })
      const client = new QueryClient({
        defaultOptions: { mutations: { retry: false } },
      })
      const config = parseSidebarModulesAdmin(
        JSON.stringify({
          chat: { ...legacyChat, playground: true },
          ...savedStatus,
        })
      )
      const view = render(
        <QueryClientProvider client={client}>
          <SidebarModulesSection
            config={config}
            initialSerialized={serializeSidebarModulesAdmin(config)}
          />
        </QueryClientProvider>
      )
      try {
        expect(screen.queryByRole('switch', { name: 'Chat' })).toBeNull()
        const section = screen.getByRole('switch', { name: 'Service status' })
        const official = screen.getByRole('switch', { name: 'Official status' })
        const fingerprint = screen.getByRole('switch', {
          name: 'Channel fingerprint',
        })
        expect(section).not.toBeChecked()
        expect(official).toHaveAttribute(
          'aria-checked',
          String(expected.official)
        )
        expect(fingerprint).toHaveAttribute(
          'aria-checked',
          String(expected.fingerprint)
        )
        expect(official).toHaveAttribute('aria-disabled', 'true')
        await user.click(section)
        expect(official).not.toHaveAttribute('aria-disabled', 'true')
        const form = section.closest('form')
        expect(form).not.toBeNull()
        if (!form) throw new Error('Sidebar modules form is missing')
        fireEvent.submit(form)
        await waitFor(() => expect(put).toHaveBeenCalledTimes(1))
        const request = put.mock.calls[0]?.[1] as { key: string; value: string }
        expect(request.key).toBe('SidebarModulesAdmin')
        const saved = parseSidebarModulesAdmin(request.value)
        expect(saved.chat).toEqual(legacyChat)
        expect(saved['service-status']).toEqual(expected)
        vi.stubGlobal('localStorage', {
          getItem: () => JSON.stringify({ SidebarModulesAdmin: request.value }),
          setItem: () => undefined,
          removeItem: () => undefined,
        })
        expect(isLegacySidebarModuleEnabled('chat', 'chat')).toBe(false)
        expect(isSidebarModuleEnabled('service-status', 'official')).toBe(
          expected.official
        )
        expect(isSidebarModuleEnabled('service-status', 'fingerprint')).toBe(
          expected.fingerprint
        )
      } finally {
        view.unmount()
        client.clear()
      }
    }
  )

  it.each([ROLE.USER, ROLE.ADMIN])(
    'omits a Service status group with no destinations for role %s',
    async (role) => {
      const view = await renderSidebarMenu(
        'service-status',
        '/dashboard/overview',
        role,
        false,
        {
          'service-status': {
            enabled: true,
            official: false,
            fingerprint: true,
          },
        }
      )
      try {
        expect(Boolean(screen.queryByText('Service status'))).toBe(
          role >= ROLE.ADMIN
        )
        expect(
          Boolean(screen.queryByRole('link', { name: 'Channel fingerprint' }))
        ).toBe(role >= ROLE.ADMIN)
        expect(
          screen.queryByRole('link', { name: 'Official status' })
        ).toBeNull()
      } finally {
        view.cleanup()
      }
    }
  )

  it('the Playground route guard follows the migrated General switch', () => {
    vi.stubGlobal('localStorage', {
      getItem: () =>
        JSON.stringify({
          SidebarModulesAdmin: JSON.stringify({
            chat: { enabled: false, playground: true },
          }),
        }),
      setItem: () => undefined,
      removeItem: () => undefined,
    })
    expect(isSidebarModuleEnabled('general', 'playground')).toBe(true)

    vi.stubGlobal('localStorage', {
      getItem: () =>
        JSON.stringify({
          SidebarModulesAdmin: JSON.stringify({
            chat: { enabled: true, playground: true },
            general: { enabled: true, playground: false },
          }),
        }),
      setItem: () => undefined,
      removeItem: () => undefined,
    })
    expect(isSidebarModuleEnabled('general', 'playground')).toBe(false)
  })

  it.each([1024, 375])(
    'Service status destinations are direct keyboard links at width %s',
    async (width) => {
      vi.stubGlobal('innerWidth', width)
      const user = userEvent.setup()
      const view = await renderSidebarMenu(
        'service-status',
        '/service-status/fingerprint',
        ROLE.ADMIN
      )
      try {
        const official = screen.getByRole('link', { name: 'Official status' })
        const fingerprint = screen.getByRole('link', {
          name: 'Channel fingerprint',
        })
        expect(
          screen.queryByRole('button', { name: 'Service status' })
        ).toBeNull()
        expect(fingerprint).toHaveAttribute('data-active')
        expect(official).not.toHaveAttribute('data-active')
        official.focus()
        await user.keyboard('{Enter}')
        await waitFor(() =>
          expect(view.router.state.location.pathname).toBe('/service-status')
        )
        expect(official).toHaveAttribute('data-active')
      } finally {
        view.cleanup()
      }
    }
  )
})

describe('security sidebar visibility', () => {
  it('old configurations show Security & Access immediately after Profile and keep API Keys', () => {
    const { result } = sidebarFor(
      { personal: { enabled: true, personal: true, topup: true } },
      { personal: { enabled: true, personal: true } }
    )
    expect(
      result.current
        .find((group) => group.id === 'personal')
        ?.items.map((item) => item.title)
    ).toEqual(['Wallet', 'Profile', 'Security & Access'])
    expect(
      result.current
        .flatMap((group) => group.items)
        .some((item) => item.title === 'API Keys')
    ).toBe(true)
  })
  it.each([
    [{ personal: { enabled: true, security: false } }, undefined],
    [{ personal: { enabled: false } }, { personal: { security: true } }],
    [undefined, { personal: { enabled: true, security: false } }],
    [undefined, { personal: { enabled: false } }],
  ])(
    'admin or user disablement hides Security & Access (%j, %j)',
    (admin, user) => {
      const { result } = sidebarFor(admin, user)
      expect(
        result.current
          .flatMap((group) => group.items)
          .some((item) => item.title === 'Security & Access')
      ).toBe(false)
    }
  )
  it('users without sidebar configuration permission retain the admin view', () => {
    const { result } = sidebarFor(
      undefined,
      { personal: { security: false } },
      false
    )
    expect(
      result.current
        .flatMap((group) => group.items)
        .some((item) => item.title === 'Security & Access')
    ).toBe(true)
  })
})

describe('log sidebar menu', () => {
  it('admin settings default Audit Logs to visible and preserve its independent toggle when saved', () => {
    const config = parseSidebarModulesAdmin(
      '{"console":{"enabled":true,"log":true}}'
    )
    expect(config.console.audit).toBe(true)
    config.console.audit = false
    const saved = parseSidebarModulesAdmin(serializeSidebarModulesAdmin(config))
    const { result } = sidebarFor(saved)
    const titles = logItems(result.current).map((item) => item.title)
    expect(titles).not.toContain('Audit Logs')
    expect(titles).toContain('Usage Logs')
  })

  it('hides the legacy Audit Logs link only for administrators', () => {
    const { result } = sidebarFor(undefined, undefined, true, ROLE.SUPER_ADMIN)
    const adminItems =
      result.current.find((group) => group.id === 'admin')?.items ?? []

    expect(logItems(result.current).map((item) => item.title)).not.toContain(
      'Audit Logs'
    )
    expect(adminItems).toContainEqual(
      expect.objectContaining({
        title: 'Security audit',
        url: '/security-audit',
      })
    )
  })

  it('legacy configurations show four independent log links in one collapsible menu', () => {
    const { result } = sidebarFor(
      { console: { enabled: true, log: true } },
      { console: { enabled: true, log: true } }
    )
    expect(logItems(result.current)).toMatchObject([
      { title: 'Usage Logs', url: '/usage-logs/common' },
      { title: 'Audit Logs', url: '/usage-logs/audit' },
      { title: 'Drawing Logs', url: '/usage-logs/drawing' },
      { title: 'Task Logs', url: '/usage-logs/task' },
    ])
    expect(
      result.current
        .flatMap((group) => group.items)
        .filter((item) => item.url?.startsWith('/usage-logs'))
    ).toHaveLength(0)
    const selected = logItems(result.current).filter((item) =>
      checkIsActive('/usage-logs/drawing?model=test', item)
    )
    expect(selected.map((item) => item.title)).toEqual(['Drawing Logs'])
  })

  it.each([
    [{ console: { enabled: true, audit: false } }, undefined],
    [{ console: { enabled: false } }, { console: { audit: true } }],
    [undefined, { console: { enabled: true, audit: false } }],
    [undefined, { console: { enabled: false } }],
  ])(
    'admin and personal visibility rules can hide Audit Logs (%j, %j)',
    (admin, user) => {
      const { result } = sidebarFor(admin, user)
      expect(
        logItems(result.current).some((item) => item.title === 'Audit Logs')
      ).toBe(false)
    }
  )

  it('hiding Usage Logs does not hide the independently configured Audit Logs entry', () => {
    const { result } = sidebarFor({ console: { enabled: true, log: false } })
    const titles = logItems(result.current).map((item) => item.title)
    expect(titles).not.toContain('Usage Logs')
    expect(titles).toContain('Audit Logs')
  })

  it.each([
    [{ console: { midjourney: false } }, undefined],
    [undefined, { console: { midjourney: false } }],
  ])(
    'hides only Drawing Logs when its module is disabled (%j, %j)',
    (admin, user) => {
      const { result } = sidebarFor(admin, user)
      expect(logItems(result.current).map((item) => item.title)).toEqual([
        'Usage Logs',
        'Audit Logs',
        'Task Logs',
      ])
    }
  )

  it('retains Drawing Logs when the other three modules are disabled', () => {
    const { result } = sidebarFor({
      console: { log: false, audit: false, task: false },
    })
    expect(logItems(result.current)).toMatchObject([
      { title: 'Drawing Logs', url: '/usage-logs/drawing' },
    ])
  })

  it.each([
    [
      { console: { log: false, audit: false, midjourney: false, task: false } },
      undefined,
    ],
    [
      undefined,
      { console: { log: false, audit: false, midjourney: false, task: false } },
    ],
    [{ console: { enabled: false } }, undefined],
  ])('hides the empty Logs menu (%j, %j)', (admin, user) => {
    const { result } = sidebarFor(admin, user)
    expect(
      result.current
        .flatMap((group) => group.items)
        .some((item) => item.title === 'Logs')
    ).toBe(false)
  })
})

describe('log menu interaction', () => {
  it.each([
    { role: ROLE.USER, width: 1024 },
    { role: ROLE.ADMIN, width: 1024 },
    { role: ROLE.USER, width: 390 },
  ])(
    'expands the active log menu and supports keyboard collapse/navigation (%j)',
    async ({ role, width }) => {
      vi.stubGlobal('innerWidth', width)
      const user = userEvent.setup()
      const view = await renderSidebarMenu(
        'general',
        '/usage-logs/drawing',
        role
      )
      try {
        const trigger = screen.getByRole('button', { name: 'Logs' })
        expect(trigger).toHaveAttribute('aria-expanded', 'true')
        expect(
          screen.getByRole('link', { name: 'Drawing Logs' })
        ).toHaveAttribute('data-active')
        expect(
          screen.getByRole('link', { name: 'Task Logs' })
        ).not.toHaveAttribute('data-active')
        trigger.focus()
        await user.keyboard('{Enter}')
        expect(trigger).toHaveAttribute('aria-expanded', 'false')
        await user.keyboard('{Enter}')
        expect(trigger).toHaveAttribute('aria-expanded', 'true')
        await user.click(screen.getByRole('link', { name: 'Task Logs' }))
        await waitFor(() =>
          expect(view.router.state.location.pathname).toBe('/usage-logs/task')
        )
        expect(screen.getByRole('link', { name: 'Task Logs' })).toHaveAttribute(
          'data-active'
        )
        expect(
          screen.getByRole('link', { name: 'Drawing Logs' })
        ).not.toHaveAttribute('data-active')
      } finally {
        view.cleanup()
      }
    }
  )

  it('offers all four log destinations when the desktop sidebar is collapsed', async () => {
    vi.stubGlobal('innerWidth', 1024)
    const user = userEvent.setup()
    const view = await renderSidebarMenu(
      'general',
      '/usage-logs/drawing',
      ROLE.USER,
      true
    )
    try {
      await user.click(screen.getByRole('button', { name: 'Logs' }))
      expect(
        screen.getAllByRole('menuitem').map((item) => item.textContent)
      ).toEqual(['Usage Logs', 'Audit Logs', 'Drawing Logs', 'Task Logs'])
      await user.click(screen.getByRole('menuitem', { name: 'Audit Logs' }))
      await waitFor(() =>
        expect(view.router.state.location.pathname).toBe('/usage-logs/audit')
      )
    } finally {
      view.cleanup()
    }
  })
})

describe('code administration menu', () => {
  it('groups both existing destinations under an administrator-only parent', () => {
    const { result } = sidebarFor(
      {
        admin: { enabled: true, redemption: true },
      },
      undefined,
      true,
      ROLE.ADMIN
    )
    const adminItems =
      result.current.find((group) => group.id === 'admin')?.items ?? []
    expect(adminItems.find((item) => item.title === 'Codes')).toMatchObject({
      requiredRole: ROLE.ADMIN,
      items: [
        {
          title: 'Invitation codes',
          url: '/invitation-codes',
          requiredRole: ROLE.ADMIN,
        },
        { title: 'Redemption Codes', url: '/redemption-codes' },
      ],
    })
    expect(
      adminItems.some(
        (item) =>
          item.url === '/invitation-codes' || item.url === '/redemption-codes'
      )
    ).toBe(false)
  })

  it.each([
    [{ admin: { invitation: false } }, undefined, 'Redemption Codes'],
    [undefined, { admin: { invitation: false } }, 'Redemption Codes'],
    [{ admin: { redemption: false } }, undefined, 'Invitation codes'],
    [undefined, { admin: { redemption: false } }, 'Invitation codes'],
  ])(
    'preserves the independent module switches (%j, %j)',
    (admin, user, remaining) => {
      const { result } = sidebarFor(admin, user, true, ROLE.ADMIN)
      expect(codeItems(result.current).map((item) => item.title)).toEqual([
        remaining,
      ])
    }
  )

  it.each([
    [
      { admin: { invitation: false, redemption: false } },
      { admin: { invitation: true, redemption: true } },
    ],
    [undefined, { admin: { invitation: false, redemption: false } }],
    [{ admin: { enabled: false } }, undefined],
  ])(
    'hides the parent when neither child is available (%j, %j)',
    (admin, user) => {
      const { result } = sidebarFor(admin, user)
      expect(
        result.current
          .flatMap((group) => group.items)
          .some((item) => item.title === 'Codes')
      ).toBe(false)
    }
  )

  it.each([ROLE.GUEST, ROLE.USER, ROLE.ADMIN, ROLE.SUPER_ADMIN])(
    'preserves administrator visibility for role %s',
    async (role) => {
      const view = await renderSidebarMenu('admin', '/invitation-codes', role)
      try {
        const visible = role >= ROLE.ADMIN
        expect(Boolean(screen.queryByRole('button', { name: 'Codes' }))).toBe(
          visible
        )
        expect(
          Boolean(screen.queryByRole('link', { name: 'Invitation codes' }))
        ).toBe(visible)
        expect(
          Boolean(screen.queryByRole('link', { name: 'Redemption Codes' }))
        ).toBe(visible)
      } finally {
        view.cleanup()
      }
    }
  )

  it.each([1024, 390])(
    'supports keyboard expansion and active child navigation at width %s',
    async (width) => {
      vi.stubGlobal('innerWidth', width)
      const user = userEvent.setup()
      const view = await renderSidebarMenu(
        'admin',
        '/invitation-codes',
        ROLE.ADMIN
      )
      try {
        const trigger = screen.getByRole('button', { name: 'Codes' })
        expect(trigger).toHaveAttribute('aria-expanded', 'true')
        expect(
          screen.getByRole('link', { name: 'Invitation codes' })
        ).toHaveAttribute('data-active')
        expect(
          screen.getByRole('link', { name: 'Redemption Codes' })
        ).not.toHaveAttribute('data-active')
        trigger.focus()
        await user.keyboard('{Enter}')
        expect(trigger).toHaveAttribute('aria-expanded', 'false')
        await user.keyboard('{Enter}')
        expect(trigger).toHaveAttribute('aria-expanded', 'true')
        await user.click(screen.getByRole('link', { name: 'Redemption Codes' }))
        await waitFor(() =>
          expect(view.router.state.location.pathname).toBe('/redemption-codes')
        )
        expect(
          screen.getByRole('link', { name: 'Redemption Codes' })
        ).toHaveAttribute('data-active')
        expect(
          screen.getByRole('link', { name: 'Invitation codes' })
        ).not.toHaveAttribute('data-active')
      } finally {
        view.cleanup()
      }
    }
  )

  it('keeps both destinations accessible from the collapsed sidebar', async () => {
    vi.stubGlobal('innerWidth', 1024)
    const user = userEvent.setup()
    const view = await renderSidebarMenu(
      'admin',
      '/redemption-codes',
      ROLE.ADMIN,
      true
    )
    try {
      const trigger = screen.getByRole('button', { name: 'Codes' })
      expect(trigger).toHaveAttribute('data-active')
      await user.click(trigger)
      expect(
        screen.getAllByRole('menuitem').map((item) => item.textContent)
      ).toEqual(['Invitation codes', 'Redemption Codes'])
      await user.click(
        screen.getByRole('menuitem', { name: 'Invitation codes' })
      )
      await waitFor(() =>
        expect(view.router.state.location.pathname).toBe('/invitation-codes')
      )
    } finally {
      view.cleanup()
    }
  })
})

describe('model pricing badge', () => {
  function issue(modelName: string, pluginKey: string): ModelPricingIssue {
    return {
      model_name: modelName,
      plugin_key: pluginKey,
      plugin_name: pluginKey,
      reason: 'unconfigured',
    }
  }

  /** Lists the sidebar entries of the current view that carry a badge. */
  function BadgedEntries() {
    const { navGroups } = useSidebarView()
    const entries = navGroups
      .flatMap((group) => group.items)
      .flatMap((item) => [item, ...(item.items ?? [])])
      .filter((item) => item.badge)
    return (
      <ul aria-label='Badged entries'>
        {entries.map((item) => (
          <li key={item.title}>{`${item.title}: ${item.badge}`}</li>
        ))}
      </ul>
    )
  }

  async function renderSidebar(
    path: string,
    role: number,
    issues: () => ModelPricingIssue[]
  ) {
    const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
      data: {
        success: true,
        data: url === '/api/option/model_pricing/issues' ? issues() : {},
      },
    }))
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    })
    client.setQueryData(['status'], { SidebarModulesAdmin: '' })
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'root',
      role,
      permissions: seniorAdminPermissions(),
    })
    const router = createRouter({
      routeTree: createRootRoute({ component: BadgedEntries }),
      history: createMemoryHistory({ initialEntries: [path] }),
    })
    await router.load()
    render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    )
    return { client, get }
  }

  function badgedEntries() {
    return screen
      .getByRole('list', { name: 'Badged entries' })
      .querySelectorAll('li')
  }

  it('counts each task model once on the System Settings entry of the main sidebar', async () => {
    await renderSidebar('/dashboard/overview', ROLE.SUPER_ADMIN, () => [
      issue('kling-v3', 'kling'),
      issue('shared-video', 'alpha'),
      issue('shared-video', 'beta'),
    ])

    expect(await screen.findByText('System Settings: 2')).toBeInTheDocument()
    expect(badgedEntries()).toHaveLength(1)
  })

  it('inside System Settings shows the count on Billing & Payment and Model Pricing', async () => {
    await renderSidebar('/system-settings/site', ROLE.SUPER_ADMIN, () => [
      issue('kling-v3', 'kling'),
    ])

    expect(await screen.findByText('Model Pricing: 1')).toBeInTheDocument()
    expect(screen.getByText('Billing & Payment: 1')).toBeInTheDocument()
    expect(badgedEntries()).toHaveLength(2)
  })

  it('follows plugin changes and saved prices without a page reload', async () => {
    let issues = [issue('kling-v3', 'kling')]
    const { client } = await renderSidebar(
      '/dashboard/overview',
      ROLE.SUPER_ADMIN,
      () => issues
    )
    await screen.findByText('System Settings: 1')

    // A plugin action refreshes the count it may have changed.
    issues = [issue('kling-v3', 'kling'), issue('vidu-q3', 'vidu')]
    await act(() =>
      client.invalidateQueries({ queryKey: MODEL_PRICING_ISSUES_QUERY_KEY })
    )
    expect(await screen.findByText('System Settings: 2')).toBeInTheDocument()

    // Every pricing save runs this invalidation.
    issues = []
    await act(() => invalidateModelPricing(client))
    await waitFor(() => expect(badgedEntries()).toHaveLength(0))
  })

  it('never asks for the count below the super administrator role', async () => {
    const { get } = await renderSidebar(
      '/dashboard/overview',
      ROLE.ADMIN,
      () => [issue('kling-v3', 'kling')]
    )

    expect(
      await screen.findByRole('list', { name: 'Badged entries' })
    ).toBeInTheDocument()
    expect(get).not.toHaveBeenCalledWith('/api/option/model_pricing/issues')
    expect(badgedEntries()).toHaveLength(0)
  })
})
