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
import z from 'zod'

import { Rankings } from '@/features/rankings'
import { prefetchRankings } from '@/features/rankings/hooks/use-rankings'
import {
  normalizeRankingPeriod,
  RANKING_PERIOD_VALUES,
} from '@/features/rankings/types'
import { getModuleAccessForGuard } from '@/lib/nav-modules'
import { useAuthStore } from '@/stores/auth-store'

const rankingsSearchSchema = z.object({
  period: z.enum(RANKING_PERIOD_VALUES).optional().catch(undefined),
})

export const Route = createFileRoute('/rankings/')({
  validateSearch: rankingsSearchSchema,
  beforeLoad: async ({ context, location }) => {
    // Start the public rankings read immediately. The page payload is global
    // and not viewer-scoped, and the guard below still enforces module access
    // and auth before the route renders; prefetching only removes the idle
    // wait between the status gate and the component mount.
    void prefetchRankings(
      context.queryClient,
      normalizeRankingPeriod(location.search?.period as string | undefined)
    )
    const access = await getModuleAccessForGuard(
      context.queryClient,
      'rankings'
    )
    if (!access.enabled) {
      throw redirect({ to: '/' })
    }
    if (access.requireAuth) {
      const { auth } = useAuthStore.getState()
      if (!auth.user) {
        throw redirect({
          to: '/sign-in',
          search: { redirect: location.href },
        })
      }
    }
  },
  component: Rankings,
})
