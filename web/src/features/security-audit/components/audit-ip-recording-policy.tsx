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
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { SettingsPageProvider } from '@/features/system-settings/components/settings-page-context'
import { LogSettingsSection } from '@/features/system-settings/maintenance/log-settings-section'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

/**
 * The site-wide IP recording policy, rendered through the existing log
 * settings module so the option key, its default and its save path keep one
 * definition.
 *
 * The value comes from the audit settings projection, not `/api/option/`:
 * reading the whole option store needs root, while audit readers may hold only
 * the audit grant. Saving is the ordinary option batch write, which stays
 * root-only, so a non-root reader sees the policy without a control.
 */
export function AuditIpRecordingPolicy(props: { recordIpEnabled: boolean }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [actionsContainer, setActionsContainer] =
    useState<HTMLDivElement | null>(null)
  const role = useAuthStore((state) => state.auth.user?.role ?? 0)
  const isRoot = role >= ROLE.SUPER_ADMIN

  return (
    <section className='bg-card space-y-2 rounded-xl border p-3 sm:p-4'>
      <div className='flex min-w-0 flex-wrap items-start justify-between gap-2'>
        <div className='min-w-0 space-y-1'>
          <h3 className='flex items-center gap-2 text-sm font-semibold'>
            {t('IP recording')}
            <StatusBadge
              label={props.recordIpEnabled ? t('Enabled') : t('Disabled')}
              variant={props.recordIpEnabled ? 'success' : 'neutral'}
              copyable={false}
            />
          </h3>
          <p className='text-muted-foreground text-xs'>
            {props.recordIpEnabled
              ? t(
                  'Logs keep the caller IP of each request. This is a site policy, not a user preference.'
                )
              : t(
                  'Logs do not keep the caller IP. This is a site policy, not a user preference.'
                )}
          </p>
        </div>
        <div ref={setActionsContainer} />
      </div>
      {isRoot ? (
        <SettingsPageProvider actionsContainer={actionsContainer}>
          <LogSettingsSection
            sections={['ip-recording']}
            onSaved={() => {
              void queryClient.invalidateQueries({
                queryKey: ['security-audit-settings'],
              })
            }}
            defaultValues={{
              LogConsumeEnabled: false,
              'log_setting.user_export_enabled': true,
              'log_setting.max_range_days': 365,
              'log_setting.retention_days': 0,
              'log_setting.usage_event_retention_days': 0,
              'log_setting.usage_event_cleanup_batch': 500,
              'log_setting.request_content_retention_days': 0,
              'log_setting.request_content_enabled': true,
              'log_setting.request_content_capacity_bytes': 0,
              'log_setting.total_capacity_bytes': 0,
              'log_setting.request_content_max_bytes': 262144,
              'log_setting.record_ip_enabled': props.recordIpEnabled,
              'system_task_setting.retention_days': 30,
            }}
          />
        </SettingsPageProvider>
      ) : (
        <p className='text-muted-foreground text-xs'>
          {t('Only a root administrator can change the IP recording policy.')}
        </p>
      )}
    </section>
  )
}
