import { createFileRoute, redirect } from '@tanstack/react-router'
import { z } from 'zod'

import { Accounts } from '@/features/accounts'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/_authenticated/accounts/')({
  beforeLoad: () => {
    if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
      throw redirect({ to: '/403' })
    }
  },
  validateSearch: z.object({
    page: z.number().int().positive().optional().catch(1),
    pageSize: z.number().int().min(1).max(100).optional().catch(20),
    filter: z.string().max(100).optional().catch(''),
    source: z.array(z.string()).optional().catch([]),
    platform: z.array(z.string()).optional().catch([]),
    type: z.array(z.string()).optional().catch([]),
    status: z.array(z.string()).optional().catch([]),
    group_name: z.array(z.string()).optional().catch([]),
    pinned: z.array(z.string()).optional().catch([]),
    visibility: z.array(z.string()).optional().catch([]),
    sort: z.array(z.string()).optional().catch([]),
  }),
  component: Accounts,
})
