import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { AccountsProvider } from './components/accounts-provider'
import { AccountsTable } from './components/accounts-table'

export function Accounts() {
  const user = useAuthStore((state) => state.auth.user)
  const sid = useAuthStore((state) => state.auth.session?.sid ?? '')
  if (user?.role !== ROLE.SUPER_ADMIN) return null
  return (
    <AccountsProvider key={`${user.id}:${user.role}:${sid}`}>
      <AccountsTable />
    </AccountsProvider>
  )
}
