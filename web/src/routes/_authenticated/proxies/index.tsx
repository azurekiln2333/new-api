import { createFileRoute, redirect } from '@tanstack/react-router'

import { Proxies } from '@/features/proxies'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/_authenticated/proxies/')({
  beforeLoad: () => {
    const auth = useAuthStore.getState().auth
    if (auth.user?.role !== ROLE.SUPER_ADMIN || !auth.session?.sid) {
      throw redirect({ to: '/403' })
    }
  },
  component: Proxies,
})
