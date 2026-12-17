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
  Activity,
  Archive,
  Box,
  ClipboardList,
  CreditCard,
  FileText,
  Fingerprint,
  FlaskConical,
  Gauge,
  Image,
  Key,
  LayoutDashboard,
  ListTodo,
  PlugZap,
  Radio,
  ServerCog,
  Settings,
  ShieldCheck,
  Ticket,
  User,
  Users,
  Wallet,
  Workflow,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type { SidebarBadges, SidebarData } from '@/components/layout/types'
import { hasPermission } from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

/**
 * Root navigation groups for the application sidebar.
 *
 * These are shown when the URL does not match any nested sidebar view
 * registered in `layout/lib/sidebar-view-registry.ts`.
 */
export function useSidebarData(badges: SidebarBadges = {}): SidebarData {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const sid = useAuthStore((state) => state.auth.session?.sid)
  const canReadErrors =
    !!sid &&
    !!user &&
    user.role >= ROLE.ADMIN &&
    hasPermission(user, 'log', 'read')
  const serviceStatusItems = [
    {
      title: t('Official status'),
      url: '/service-status',
      icon: Activity,
    },
    ...(user && user.role >= ROLE.ADMIN
      ? [
          {
            title: t('Channel fingerprint'),
            url: '/service-status/fingerprint',
            icon: Fingerprint,
            requiredRole: ROLE.ADMIN,
          },
        ]
      : []),
  ]

  return {
    navGroups: [
      {
        id: 'general',
        title: t('General'),
        items: [
          {
            title: t('Overview'),
            url: '/dashboard/overview',
            icon: Activity,
          },
          {
            title: t('Dashboard'),
            url: '/dashboard/models',
            icon: LayoutDashboard,
          },
          {
            title: t('API Keys'),
            url: '/keys',
            icon: Key,
          },
          {
            title: t('Playground'),
            url: '/playground',
            icon: FlaskConical,
          },
          {
            title: t('Logs'),
            icon: FileText,
            items: [
              {
                title: t('Usage Logs'),
                url: '/usage-logs/common',
                icon: FileText,
              },
              ...(canReadErrors
                ? [
                    {
                      title: t('Error Monitor'),
                      url: '/usage-logs/errors',
                      icon: Activity,
                      requiredRole: ROLE.ADMIN,
                    },
                  ]
                : []),
              ...(!user || user.role < ROLE.ADMIN
                ? [
                    {
                      title: t('Audit Logs'),
                      url: '/usage-logs/audit',
                      icon: ClipboardList,
                    },
                  ]
                : []),
              {
                title: t('Drawing Logs'),
                url: '/usage-logs/drawing',
                icon: Image,
              },
              {
                title: t('Task Logs'),
                url: '/usage-logs/task',
                icon: ListTodo,
              },
            ],
          },
        ],
      },
      ...(serviceStatusItems.length > 0
        ? [
            {
              id: 'service-status',
              title: t('Service status'),
              items: serviceStatusItems,
            },
          ]
        : []),
      {
        id: 'personal',
        title: t('Personal'),
        items: [
          {
            title: t('Wallet'),
            url: '/wallet',
            icon: Wallet,
          },
          {
            title: t('Profile'),
            url: '/profile',
            icon: User,
          },
          {
            title: t('Security & Access'),
            url: '/security',
            icon: ShieldCheck,
          },
        ],
      },
      {
        id: 'admin',
        title: t('Admin'),
        items: [
          ...(user &&
          user.role >= ROLE.ADMIN &&
          hasPermission(user, 'audit', 'read')
            ? [
                {
                  title: t('Security audit'),
                  url: '/security-audit',
                  icon: ShieldCheck,
                  requiredRole: ROLE.ADMIN,
                },
              ]
            : []),
          ...(user &&
          user.role >= ROLE.ADMIN &&
          (hasPermission(user, 'ops', 'dashboard') ||
            hasPermission(user, 'ops', 'system_logs') ||
            hasPermission(user, 'ops', 'alert_rules'))
            ? [
                {
                  title: t('Ops monitoring'),
                  url: '/ops-monitor',
                  icon: Gauge,
                  requiredRole: ROLE.ADMIN,
                },
              ]
            : []),
          {
            title: t('Channels'),
            url: '/channels',
            icon: Radio,
          },
          ...(user?.role === ROLE.SUPER_ADMIN
            ? [
                {
                  title: t('Accounts'),
                  url: '/accounts',
                  icon: Users,
                  requiredRole: ROLE.SUPER_ADMIN,
                },
              ]
            : []),
          {
            title: t('Proxies'),
            url: '/proxies',
            icon: ServerCog,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('Backup & Restore'),
            url: '/ops-backup',
            icon: Archive,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('Models'),
            url: '/models/routing',
            activeUrls: ['/models/metadata'],
            icon: Box,
          },
          {
            title: t('Users'),
            url: '/users',
            icon: Users,
          },
          {
            title: t('Codes'),
            icon: Ticket,
            requiredRole: ROLE.ADMIN,
            items: [
              {
                title: t('Invitation codes'),
                url: '/invitation-codes',
                icon: Ticket,
                requiredRole: ROLE.ADMIN,
              },
              {
                title: t('Redemption Codes'),
                url: '/redemption-codes',
                icon: Ticket,
              },
            ],
          },
          {
            title: t('Subscriptions'),
            url: '/subscriptions',
            icon: CreditCard,
          },
          {
            title: t('System Info'),
            url: '/system-info',
            icon: ServerCog,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('Plugins'),
            url: '/task-plugins',
            icon: PlugZap,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('Request processing'),
            url: '/request-processing',
            icon: Workflow,
            requiredRole: ROLE.SUPER_ADMIN,
          },
          {
            title: t('System Settings'),
            url: '/system-settings/site',
            activeUrls: ['/system-settings'],
            icon: Settings,
            requiredRole: ROLE.SUPER_ADMIN,
            // Model pricing lives in System Settings.
            badge: badges.modelPricing,
          },
        ],
      },
    ],
  }
}
