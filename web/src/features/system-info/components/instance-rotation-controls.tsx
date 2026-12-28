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
import { Loader2, Power, PowerOff } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { toIntlLocale } from '@/i18n/languages'
import { hasPermission } from '@/lib/admin-permissions'
import { formatTimestampRelative, formatTimestampToDate } from '@/lib/format'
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

type InstanceRotationStatusProps = {
  rotation?: InstanceRotation
  compact?: boolean
}

/** Two-line DNS rotation cell: badges, then a relative last-check line. */
export function InstanceRotationStatus(props: InstanceRotationStatusProps) {
  const { t, i18n } = useTranslation()
  const rotation = props.rotation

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

  // Only the healthy-and-active state is "normal"; every other combination
  // shows both badges so the mismatch is visible.
  const consistent = rotation.health === 'healthy' && rotation.dns === 'active'
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const relativeCheck =
    rotation.last_check > 0
      ? formatTimestampRelative(rotation.last_check, 'seconds', locale)
      : ''
  const exactCheck =
    rotation.last_check > 0
      ? t('Last checked {{time}}', {
          time: formatTimestampToDate(rotation.last_check),
        })
      : t('Not checked yet')
  let probeModeLabel = 'Direct HTTP probe'
  if (rotation.probe_mode === 'origin_ca') {
    probeModeLabel = 'Cloudflare Origin CA'
  } else if (rotation.probe_mode === 'public') {
    probeModeLabel = 'Publicly trusted certificate'
  }
  const tooltipLines = [
    t('Probe: {{mode}}', { mode: t(probeModeLabel) }),
    ...(rotation.probe_mode === 'direct'
      ? [t('Port {{port}}', { port: rotation.port })]
      : []),
    exactCheck,
  ].filter(Boolean)

  return (
    <TooltipProvider delay={100}>
      <Tooltip>
        <TooltipTrigger
          data-testid='instance-rotation-status'
          className={cn(
            'flex min-w-0 cursor-default flex-col gap-0.5 text-left focus-visible:ring-2 focus-visible:outline-none',
            props.compact && 'min-w-0'
          )}
        >
          <span className='flex flex-wrap items-center gap-1.5'>
            <Badge variant={HEALTH_VARIANT[rotation.health]}>
              {t(rotation.health)}
            </Badge>
            {!consistent && (
              <Badge variant={DNS_VARIANT[rotation.dns]}>
                {t(rotation.dns)}
              </Badge>
            )}
          </span>
          <span className='text-muted-foreground text-[11px]'>
            {relativeCheck}
          </span>
        </TooltipTrigger>
        <TooltipContent className='max-w-80'>
          <div className='space-y-0.5 text-xs'>
            {tooltipLines.map((line) => (
              <div key={line}>{line}</div>
            ))}
          </div>
        </TooltipContent>
      </Tooltip>
    </TooltipProvider>
  )
}

type InstanceRotationActionProps = {
  nodeName: string
  rotation?: InstanceRotation
}

/** Icon button in the row actions column that removes or restores rotation. */
export function InstanceRotationAction(props: InstanceRotationActionProps) {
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

  if (
    !canManage ||
    !rotation ||
    !rotation.enabled ||
    rotation.dns === 'disabled'
  ) {
    return null
  }

  const isManualOut = rotation.manual_out
  const canRestore = rotation.health === 'healthy'
  const nextManualOut = !isManualOut
  const label = nextManualOut
    ? t('Remove from DNS rotation')
    : t('Restore DNS rotation')
  const blocked = !nextManualOut && !canRestore
  const busy = isPending || verification.isActive
  const tooltip = blocked
    ? t('Restore is available after a healthy probe.')
    : label

  const submitRotation = async () => {
    if (isPending) return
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

  let icon = <PowerOff className='size-4' aria-hidden='true' />
  if (busy) {
    icon = <Loader2 className='size-4 animate-spin' aria-hidden='true' />
  } else if (isManualOut) {
    icon = <Power className='size-4' aria-hidden='true' />
  }

  return (
    <>
      <TooltipProvider delay={100}>
        <Tooltip>
          <TooltipTrigger render={<span className='inline-flex shrink-0' />}>
            <Button
              type='button'
              variant='ghost'
              size='icon-sm'
              disabled={busy || blocked}
              onClick={() => setConfirmOpen(true)}
              aria-label={label}
              className={
                nextManualOut
                  ? 'text-destructive hover:text-destructive'
                  : 'text-emerald-600 hover:text-emerald-600 dark:text-emerald-400 dark:hover:text-emerald-400'
              }
            >
              {icon}
            </Button>
          </TooltipTrigger>
          <TooltipContent>{tooltip}</TooltipContent>
        </Tooltip>
      </TooltipProvider>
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
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}

type InstanceRotationControlsProps = {
  nodeName: string
  rotation?: InstanceRotation
  compact?: boolean
}

/**
 * @deprecated Kept for compatibility. New code should compose
 * InstanceRotationStatus and InstanceRotationAction so the action can sit in
 * the row's actions column.
 */
export function InstanceRotationControls(props: InstanceRotationControlsProps) {
  return (
    <div className='flex flex-col gap-1.5'>
      <InstanceRotationStatus
        rotation={props.rotation}
        compact={props.compact}
      />
      <InstanceRotationAction
        nodeName={props.nodeName}
        rotation={props.rotation}
      />
    </div>
  )
}
