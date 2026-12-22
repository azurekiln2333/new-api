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
  CircleAlert,
  ClipboardList,
  CreditCard,
  FileText,
  Fingerprint,
  FlaskConical,
  Gauge,
  Gift,
  House,
  Image,
  Key,
  KeyRound,
  LayoutDashboard,
  ListTodo,
  LockKeyhole,
  Logs,
  PlugZap,
  Radio,
  ServerCog,
  Settings,
  ShieldCheck,
  Ticket,
  User,
  UserCog,
  UserPlus,
  Users,
  Wallet,
  Waypoints,
  Workflow,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import type { SidebarBadges, SidebarData } from '@/components/layout/types'
import { hasPermission, isAdminRole } from '@/lib/admin-permissions'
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
  const isAdmin = !!user && isAdminRole(user.role)
  const can = (resource: string, action: string) =>
    isAdmin && hasPermission(user, resource, action)
  const canReadErrors = !!sid && can('log', 'read')
  // A non-administrator keeps the legacy audit log link. Administrators read the
  // audit center instead, which the Admin group already links as "Security
  // audit"; repeating it in the Logs group would duplicate that destination.
  const auditLogItem = isAdmin
    ? null
    : {
        title: t('Audit Logs'),
        url: '/usage-logs/audit',
        icon: ClipboardList,
      }
  const serviceStatusItems = [
    {
      title: t('Official status'),
      url: '/service-status',
      icon: Activity,
    },
    ...(can('channel', 'read')
      ? [
          {
            title: t('Channel fingerprint'),
            url: '/service-status/fingerprint',
            icon: Fingerprint,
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
            icon: House,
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
            icon: Logs,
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
                      icon: CircleAlert,
                    },
                  ]
                : []),
              ...(auditLogItem ? [auditLogItem] : []),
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
            icon: LockKeyhole,
          },
        ],
      },
      {
        id: 'admin',
        title: t('Admin'),
        items: [
          ...(can('audit', 'read')
            ? [
                {
                  title: t('Security audit'),
                  url: '/security-audit',
                  icon: ShieldCheck,
                },
              ]
            : []),
          ...(isAdmin &&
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
          ...(can('channel', 'read')
            ? [
                {
                  title: t('Channels'),
                  url: '/channels',
                  icon: Radio,
                },
              ]
            : []),
          ...(user?.role === ROLE.SUPER_ADMIN
            ? [
                {
                  title: t('Accounts'),
                  url: '/accounts',
                  icon: KeyRound,
                },
              ]
            : []),
          ...(can('model', 'read') || can('account_key', 'read')
            ? [
                {
                  title: t('Models'),
                  url: '/models/routing',
                  activeUrls: ['/models/metadata'],
                  icon: Box,
                },
              ]
            : []),
          ...(can('user_admin', 'read')
            ? [
                {
                  title: t('Users'),
                  url: '/users',
                  icon: Users,
                },
                {
                  title: t('Roles and Permissions'),
                  url: '/roles',
                  icon: UserCog,
                },
              ]
            : []),
          ...(can('invitation', 'read') || can('redemption', 'read')
            ? [
                {
                  title: t('Codes'),
                  icon: Ticket,
                  requiredRole: ROLE.ADMIN,
                  items: [
                    ...(can('invitation', 'read')
                      ? [
                          {
                            title: t('Invitation codes'),
                            url: '/invitation-codes',
                            icon: UserPlus,
                            requiredRole: ROLE.ADMIN,
                          },
                        ]
                      : []),
                    ...(can('redemption', 'read')
                      ? [
                          {
                            title: t('Redemption Codes'),
                            url: '/redemption-codes',
                            icon: Gift,
                          },
                        ]
                      : []),
                  ],
                },
              ]
            : []),
          ...(can('subscription', 'read')
            ? [
                {
                  title: t('Subscriptions'),
                  url: '/subscriptions',
                  icon: CreditCard,
                },
              ]
            : []),
          ...(can('instance', 'read')
            ? [
                {
                  title: t('System Info'),
                  url: '/system-info',
                  icon: ServerCog,
                },
              ]
            : []),
          ...(user?.role === ROLE.SUPER_ADMIN
            ? [
                {
                  title: t('Proxies'),
                  url: '/proxies',
                  icon: Waypoints,
                },
                {
                  title: t('Backup & Restore'),
                  url: '/ops-backup',
                  icon: Archive,
                },
              ]
            : []),
          ...(user?.role === ROLE.SUPER_ADMIN
            ? [
                {
                  title: t('Plugins'),
                  url: '/task-plugins',
                  icon: PlugZap,
                },
              ]
            : []),
          ...(user?.role === ROLE.SUPER_ADMIN && can('request_plugin', 'read')
            ? [
                {
                  title: t('Request processing'),
                  url: '/request-processing',
                  icon: Workflow,
                },
              ]
            : []),
          ...(user?.role === ROLE.SUPER_ADMIN
            ? [
                {
                  title: t('System Settings'),
                  url: '/system-settings/site',
                  activeUrls: ['/system-settings'],
                  icon: Settings,
                  badge: badges.modelPricing,
                },
              ]
            : []),
        ],
      },
    ],
  }
}
