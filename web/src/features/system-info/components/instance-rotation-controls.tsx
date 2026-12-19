import { useQueryClient } from '@tanstack/react-query'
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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { hasPermission } from '@/lib/admin-permissions'
import { formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  digestInstanceDNSBody,
  updateInstanceRotation,
} from '../instance-dns-api'
import type {
  InstanceDNSStatus,
  InstanceHealthStatus,
  InstanceRotation,
  SystemInstance,
} from '../types'

type InstanceRotationControlsProps = {
  nodeName: string
  rotation?: InstanceRotation
  compact?: boolean
}

const HEALTH_VARIANT: Record<
  InstanceHealthStatus,
  'default' | 'destructive' | 'outline' | 'secondary' | 'warning'
> = {
  healthy: 'default',
  unhealthy: 'destructive',
  stale: 'warning',
  unconfigured: 'secondary',
  duplicate: 'warning',
  unknown: 'secondary',
  tls_failed: 'destructive',
  identity_failed: 'destructive',
  unreachable: 'destructive',
}

const DNS_VARIANT: Record<
  InstanceDNSStatus,
  'default' | 'destructive' | 'outline' | 'secondary' | 'warning'
> = {
  active: 'default',
  pending: 'warning',
  removed: 'secondary',
  conflict: 'destructive',
  last_healthy: 'outline',
  error: 'destructive',
  disabled: 'secondary',
}

export function InstanceRotationControls(props: InstanceRotationControlsProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [confirmOpen, setConfirmOpen] = useState(false)
  const [isPending, setIsPending] = useState(false)
  const rotation = props.rotation
  const canManage = hasPermission(
    useAuthStore((state) => state.auth.user),
    'instance',
    'write'
  )
  const isManualOut = rotation?.manual_out ?? false
  const canRestore = rotation?.health === 'healthy'
  const nextManualOut = !isManualOut

  const submitRotation = async () => {
    if (!rotation || !rotation.enabled || isPending) return
    setConfirmOpen(false)
    setIsPending(true)
    const request = {
      manual_out: nextManualOut,
      version: rotation.version,
      revision: rotation.revision,
    }
    const bodyText = JSON.stringify(request)
    try {
      const digest = await digestInstanceDNSBody(bodyText, props.nodeName)
      const proof = await verification.requestVerification({
        scope: 'instance_dns.rotation',
        context: { digest },
        title: t(
          nextManualOut
            ? 'Verify instance DNS removal'
            : 'Verify instance DNS restoration'
        ),
      })
      if (!proof) return
      const updated = await updateInstanceRotation(props.nodeName, {
        bodyText,
        proofToken: proof.proof_token,
      })
      queryClient.setQueryData<SystemInstance[]>(
        ['system-info', 'instances'],
        (instances) =>
          instances?.map((instance) =>
            instance.node_name === props.nodeName
              ? { ...instance, rotation: updated }
              : instance
          )
      )
      toast.success(t('DNS rotation request submitted'))
    } catch (error) {
      handleServerError(error, t('Operation failed'))
      void queryClient.invalidateQueries({
        queryKey: ['system-info', 'instances'],
      })
    } finally {
      setIsPending(false)
    }
  }

  if (!rotation || !rotation.enabled || rotation.dns === 'disabled') {
    return (
      <span
        className='text-muted-foreground text-xs'
        title={rotation ? t('disabled') : undefined}
        aria-label={rotation ? t('disabled') : undefined}
      >
        -
      </span>
    )
  }

  const healthLabel = t(rotation.health)
  const dnsLabel = t(rotation.dns)
  let probeModeLabel = 'Direct HTTP probe'
  if (rotation.probe_mode === 'origin_ca') {
    probeModeLabel = 'Cloudflare Origin CA'
  } else if (rotation.probe_mode === 'public') {
    probeModeLabel = 'Publicly trusted certificate'
  }
  const probeDescription = [
    t('Probe: {{mode}}', { mode: t(probeModeLabel) }),
    ...(rotation.probe_mode === 'direct'
      ? [t('Port {{port}}', { port: rotation.port })]
      : []),
  ].join(' · ')

  return (
    <div
      className={cn(
        'flex min-w-36 flex-col gap-1.5',
        props.compact && 'min-w-0'
      )}
    >
      <div className='flex flex-wrap items-center gap-1.5'>
        <Badge variant={HEALTH_VARIANT[rotation.health]}>{healthLabel}</Badge>
        <Badge variant={DNS_VARIANT[rotation.dns]}>{dnsLabel}</Badge>
      </div>
      <div className='text-muted-foreground text-[11px]'>
        {probeDescription}
      </div>
      <div className='text-muted-foreground text-[11px]'>
        {rotation.last_check > 0
          ? t('Last checked {{time}}', {
              time: formatTimestampToDate(rotation.last_check),
            })
          : t('Not checked yet')}
      </div>
      {rotation.enabled && canManage && (
        <Button
          type='button'
          variant={nextManualOut ? 'outline' : 'default'}
          size='xs'
          className='mt-1 w-fit'
          disabled={
            isPending ||
            verification.isActive ||
            (!nextManualOut && !canRestore)
          }
          onClick={() => setConfirmOpen(true)}
        >
          {isPending
            ? t('Updating DNS...')
            : t(
                nextManualOut
                  ? 'Remove from DNS rotation'
                  : 'Restore DNS rotation'
              )}
        </Button>
      )}
      {isManualOut && rotation.enabled && !canRestore && (
        <span className='text-muted-foreground text-[11px]'>
          {t('Restore is available after a healthy probe.')}
        </span>
      )}
      {canManage && (
        <ConfirmDialog
          open={confirmOpen}
          onOpenChange={setConfirmOpen}
          title={t(
            nextManualOut
              ? 'Remove instance from DNS rotation'
              : 'Restore instance to DNS rotation'
          )}
          desc={t(
            nextManualOut
              ? 'New connections will stop being directed to this instance after DNS changes take effect. Existing connections are not moved.'
              : 'This instance will return to DNS rotation after two successful health checks.'
          )}
          destructive={nextManualOut}
          isLoading={isPending}
          confirmText={
            isPending
              ? t('Updating DNS...')
              : t(nextManualOut ? 'Remove instance' : 'Restore instance')
          }
          handleConfirm={() => void submitRotation()}
        />
      )}
      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}
