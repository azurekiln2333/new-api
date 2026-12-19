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

import { Models } from '@/features/models'
import { MODELS_ROUTE_SEARCH_SCHEMA } from '@/features/models/lib/route-search'
import {
  MODELS_SECTION_IDS,
  MODELS_DEFAULT_SECTION,
} from '@/features/models/section-registry'
import { hasPermission } from '@/lib/admin-permissions'
import { useAuthStore } from '@/stores/auth-store'

export const Route = createFileRoute('/_authenticated/models/$section')({
  beforeLoad: ({ params, search }) => {
    const { auth } = useAuthStore.getState()

    if (
      !hasPermission(auth.user, 'model', 'read') &&
      !hasPermission(auth.user, 'account_key', 'read')
    ) {
      throw redirect({
        to: '/403',
      })
    }

    const validSections = MODELS_SECTION_IDS as unknown as string[]
    if (
      search.section === 'priority' ||
      !validSections.includes(params.section)
    ) {
      throw redirect({
        to: '/models/$section',
        params: { section: MODELS_DEFAULT_SECTION },
        search: { ...search, section: undefined },
        replace: true,
      })
    }
  },
  validateSearch: MODELS_ROUTE_SEARCH_SCHEMA,
  component: Models,
})
