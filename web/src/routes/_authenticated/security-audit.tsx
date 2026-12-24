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
import { createFileRoute, redirect } from '@tanstack/react-router'
import { z } from 'zod'

import { SecurityAuditPage } from '@/features/security-audit'
import { hasPermission } from '@/lib/admin-permissions'
import { useAuthStore } from '@/stores/auth-store'

const TAB_VALUES = [
  'overview',
  'logs',
  'authentication',
  'sensitive',
  'anomalies',
  'interception',
  'risk',
  'prehash',
  'settings',
] as const

export const Route = createFileRoute('/_authenticated/security-audit')({
  beforeLoad: () => {
    if (!hasPermission(useAuthStore.getState().auth.user, 'audit', 'read')) {
      throw redirect({ to: '/403' })
    }
  },
  validateSearch: z.object({
    tab: z.enum(TAB_VALUES).optional().catch(undefined),
    session_id: z.string().optional().catch(undefined),
    request_id: z.string().optional().catch(undefined),
    event_id: z.string().optional().catch(undefined),
  }),
  component: SecurityAuditRoute,
})

function SecurityAuditRoute() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  return (
    <SecurityAuditPage
      search={search}
      onSearchChange={(patch) => {
        void navigate({
          search: (previous) => ({ ...previous, ...patch }),
          replace: true,
        })
      }}
    />
  )
}
