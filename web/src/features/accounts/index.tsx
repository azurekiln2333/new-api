import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { AccountsProvider } from './components/accounts-provider'
import { AccountsTable } from './components/accounts-table'
import { CpaSource } from './components/cpa-source'

export function Accounts() {
  const user = useAuthStore((state) => state.auth.user)
  const sid = useAuthStore((state) => state.auth.session?.sid ?? '')
  if (user?.role !== ROLE.SUPER_ADMIN) return null
  return <AccountSources key={`${user.id}:${user.role}:${sid}`} />
}

function AccountSources() {
  const { t } = useTranslation()
  const [source, setSource] = useState<'native' | 'cpa'>('native')
  const sourceControl = (
    <TabsList aria-label={t('Account source')}>
      <TabsTrigger value='native'>{t('new-api accounts')}</TabsTrigger>
      <TabsTrigger value='cpa'>CPA</TabsTrigger>
    </TabsList>
  )
  return (
    <AccountsProvider source={source}>
      <Tabs
        className='h-full min-h-0'
        value={source}
        onValueChange={(value) => {
          if (value === 'native' || value === 'cpa') setSource(value)
        }}
      >
        <TabsContent value='native' className='h-full min-h-0'>
          {source === 'native' && (
            <AccountsTable sourceControl={sourceControl} />
          )}
        </TabsContent>
        <TabsContent value='cpa' className='h-full min-h-0'>
          {source === 'cpa' && <CpaSource sourceControl={sourceControl} />}
        </TabsContent>
      </Tabs>
    </AccountsProvider>
  )
}
