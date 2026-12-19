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

import { AuditLogs } from '@/features/usage-logs/audit'
import { isAdminRole } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/_authenticated/usage-logs/audit')({
  beforeLoad: () => {
    const user = useAuthStore.getState().auth.user
    // Every administrator is sent to the security center; the center itself
    // decides whether the operator holds audit read and otherwise explains
    // the missing permission.
    if (user && isAdminRole(user.role)) {
      throw redirect({
        to: '/security-audit',
        search: { tab: 'logs' },
        replace: true,
      })
    }
  },
  component: AuditLogs,
})
