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
import { useTranslation } from 'react-i18next'

import { PublicLayout } from '@/components/layout'

import { KeyUsageLookupForm } from './components/key-usage-lookup-form'

/**
 * Public, no-login usage lookup.
 *
 * The page never calls a session-bearing API: the only request it makes is the
 * unauthenticated `POST /api/key-usage/lookup`. Keeping it outside
 * `_authenticated` means no route guard can create a session, and the shared
 * axios instance never refreshes or redirects on the uniform 401.
 */
export function KeyUsage() {
  const { t } = useTranslation()

  return (
    <PublicLayout>
      <div className='mx-auto flex max-w-4xl flex-col gap-6 py-8'>
        <header className='space-y-2'>
          <h1 className='text-2xl font-semibold tracking-tight'>
            {t('API Key Usage')}
          </h1>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Check the remaining quota, status, expiration and recent usage of one API key without signing in.'
            )}
          </p>
        </header>
        <KeyUsageLookupForm />
      </div>
    </PublicLayout>
  )
}
