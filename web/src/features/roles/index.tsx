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
*/
import { useQuery } from '@tanstack/react-query'
import { Check, Lock, Minus } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import {
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { getRoleCatalog } from '@/features/users/api'
import type { RoleCatalog, RoleTierDef } from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'

function adminTiers(catalog: RoleCatalog): RoleTierDef[] {
  return catalog.roles
    .filter((tier) => tier.role >= ROLE.AUDITOR)
    .sort((a, b) => a.rank - b.rank)
}

function tierLabel(tier: RoleTierDef, t: (key: string) => string): string {
  return `${tier.level} · ${t(tier.name)}`
}

function RolePermissionMatrix(props: { catalog: RoleCatalog }) {
  const { t } = useTranslation()
  const tiers = adminTiers(props.catalog)
  if (props.catalog.resources.length === 0) {
    return (
      <p className='text-muted-foreground text-sm'>
        {t('No permission resources are registered.')}
      </p>
    )
  }

  return (
    <StaticDataTable tableProps={{ 'aria-label': t('Roles and Permissions') }}>
      <TableHeader>
        <TableRow>
          <TableHead>{t('Permission')}</TableHead>
          {tiers.map((tier) => (
            <TableHead key={tier.key} className='text-center whitespace-nowrap'>
                {tierLabel(tier, t)}
            </TableHead>
          ))}
        </TableRow>
      </TableHeader>
      <TableBody>
        {props.catalog.resources.map((resource) =>
            resource.actions.map((action, index) => {
              const sensitive = props.catalog.sensitive_actions.includes(
                `${resource.resource}.${action.action}`
              )
              return (
                <TableRow key={`${resource.resource}.${action.action}`}>
                  <TableCell className='min-w-48'>
                    {index === 0 && (
                      <div className='font-medium'>{t(resource.label_key)}</div>
                    )}
                    <div className='text-muted-foreground flex items-center gap-1 text-xs'>
                      {t(action.label_key)}
                      {sensitive && (
                        <Lock
                          className='size-3'
                          aria-label={t('Requires two-step verification')}
                        />
                      )}
                    </div>
                  </TableCell>
                  {tiers.map((tier) => {
                    const granted =
                      props.catalog.grants[tier.key]?.[resource.resource]?.[
                        action.action
                      ] === true
                    return (
                      <TableCell
                        key={tier.key}
                        className='text-center'
                        aria-label={`${tierLabel(tier, t)} · ${t(action.label_key)}`}
                      >
                        <span className='sr-only'>
                          {granted ? t('Allowed') : t('Not allowed')}
                        </span>
                        {granted ? (
                          <Check
                            className='mx-auto size-4 text-emerald-600'
                            aria-hidden='true'
                          />
                        ) : (
                          <Minus
                            className='text-muted-foreground mx-auto size-4'
                            aria-hidden='true'
                          />
                        )}
                      </TableCell>
                    )
                  })}
                </TableRow>
              )
            })
        )}
      </TableBody>
    </StaticDataTable>
  )
}

export function RolesAndPermissions() {
  const { t } = useTranslation()
  const catalogQuery = useQuery({
    queryKey: ['user-role-catalog'],
    queryFn: getRoleCatalog,
    staleTime: 5 * 60 * 1000,
  })
  const catalog = catalogQuery.data

  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('Roles and Permissions')}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        {catalogQuery.isLoading && <LoadingState message={t('Loading roles')} />}
        {catalogQuery.isError && (
          <ErrorState
            title={t('Failed to load roles')}
            onRetry={() => void catalogQuery.refetch()}
          />
        )}
        {catalog && (
          <div className='space-y-4'>
            <div className='flex flex-wrap gap-2'>
              {adminTiers(catalog).map((tier) => (
                <Badge
                  key={tier.key}
                  variant={tier.role === ROLE.SUPER_ADMIN ? 'default' : 'secondary'}
                >
                  {tierLabel(tier, t)}
                </Badge>
              ))}
            </div>
            <p className='text-muted-foreground text-sm'>
              {t(
                'Each administrator tier signs in with its preset permissions. Root changes a user tier from the user edit drawer after step-up verification.'
              )}
            </p>
            <RolePermissionMatrix catalog={catalog} />
          </div>
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
