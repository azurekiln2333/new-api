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
import { Link } from '@tanstack/react-router'
import { ArrowRight, ClipboardList } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { SectionPageLayout } from '@/components/layout'
import { IconBadge } from '@/components/ui/icon-badge'
import { hasPermission } from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { AuditLogViewer } from './components/audit-log-viewer'

/**
 * `/usage-logs/audit` is kept as a stable entry point for existing bookmarks
 * and links, but it holds no second audit list: the one audit center renders
 * the same `audit_logs` rows.
 */
export function AuditLogs() {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const canReadAll =
    !!user && user.role >= ROLE.ADMIN && hasPermission(user, 'audit', 'read')
  return (
    <SectionPageLayout fixedContent>
      <SectionPageLayout.Title>{t('Audit Logs')}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        {canReadAll ? (
          <div className='flex h-full items-center justify-center'>
            <div className='max-w-lg space-y-3 text-center'>
              <IconBadge tone='chart-1' size='lg' className='mx-auto'>
                <ClipboardList />
              </IconBadge>
              <h3 className='text-base font-semibold'>
                {t('Audit logs moved to the security audit center')}
              </h3>
              <p className='text-muted-foreground text-sm'>
                {t(
                  'The security audit center shows the same audit records, with authentication, sensitive change, anomaly and retention views.'
                )}
              </p>
              <Link
                to='/security-audit'
                className='text-primary inline-flex items-center gap-1 text-sm font-medium underline-offset-4 hover:underline'
              >
                {t('Open security audit')}
                <ArrowRight className='size-3.5' />
              </Link>
            </div>
          </div>
        ) : (
          <AuditLogViewer key={user?.id} scope='self' />
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
