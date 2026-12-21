import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatTimestampToDate } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { useAuthStore } from '@/stores/auth-store'

import {
  probeCNBWorkspace,
  refreshCNBOrganizationQuota,
  rotateCNBRegistrationToken,
  setCNBOrganizationEnabled,
} from '../cnb-api'
import type { CNBOrganization } from '../cnb-types'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import { useAccounts } from '../hooks/use-accounts'

const queryName = 'cnb-organizations'

function registrationEnvironment(callbackURL: string, token: string) {
  return `CNB2API_REGISTRATION_URL=${callbackURL}\nCNB2API_REGISTRATION_TOKEN=${token}`
}

export interface CNBOrganizationActionOptions {
  onEdit?: (organization: CNBOrganization) => void
  onDelete?: (organization: CNBOrganization) => void
}

/**
 * Complete CNB organization workspace surface: quota, integration, rotation
 * and lifecycle actions. Shared by the unified credentials list row details
 * and the standalone organization list.
 */
export function CNBOrganizationDetails(
  props: CNBOrganizationActionOptions & {
    organization: CNBOrganization
    callbackURL: string
    /** Hide Edit/Delete when the surrounding row already exposes them. */
    hideFooterActions?: boolean
  }
) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const { authorizeOperation } = useAccounts()
  const [busyAction, setBusyAction] = useState('')
  const [rotateConfirmOpen, setRotateConfirmOpen] = useState(false)
  const [rotatedToken, setRotatedToken] = useState('')
  const [rotationPending, setRotationPending] = useState(false)
  const organization = props.organization
  const snippet = registrationEnvironment(props.callbackURL, rotatedToken)

  useEffect(() => {
    let previous = useAuthStore.getState().auth
    return useAuthStore.subscribe((state) => {
      const current = state.auth
      const sessionChanged =
        previous.user?.id !== current.user?.id ||
        previous.user?.role !== current.user?.role ||
        (previous.session?.sid ?? '') !== (current.session?.sid ?? '')
      previous = current
      if (!sessionChanged) return
      setRotatedToken('')
      setRotateConfirmOpen(false)
      setRotationPending(false)
      setBusyAction('')
    })
  }, [])

  const runAction = async (
    action: string,
    request: (signal: AbortSignal) => Promise<unknown>
  ) => {
    if (busyAction) return
    const owner = scope.begin()
    setBusyAction(action)
    try {
      await request(owner.signal)
      if (owner.isCurrent()) {
        await client.invalidateQueries({
          queryKey: [...scope.queryKey, queryName],
        })
      }
    } catch (error) {
      if (owner.isCurrent()) handleServerError(error)
    } finally {
      owner.finish()
      if (owner.isCurrent()) setBusyAction('')
    }
  }

  const rotateToken = async () => {
    if (rotationPending) return
    const owner = scope.begin()
    setRotationPending(true)
    try {
      const proof = await authorizeOperation(
        {
          scope: 'admin.account.manage',
          context: {
            action: 'rotate-registration-token',
            ids: [organization.id],
            expected_revision: organization.revision,
          },
        },
        {
          title: t('Rotate registration token'),
          description: t(
            'This replaces the current registration token. The old token stops working immediately.'
          ),
        },
        owner.signal
      )
      if (!proof || !owner.isCurrent()) return
      const result = await rotateCNBRegistrationToken(
        organization.id,
        organization.revision,
        proof,
        owner.signal
      )
      if (!owner.isCurrent()) return
      setRotatedToken(result.registration_token)
      setRotateConfirmOpen(false)
      await client.invalidateQueries({
        queryKey: [...scope.queryKey, queryName],
      })
    } catch (error) {
      if (owner.isCurrent()) handleServerError(error)
    } finally {
      owner.finish()
      if (owner.isCurrent()) setRotationPending(false)
    }
  }

  const buckets = organization.quota_snapshot?.quota_buckets ?? []
  const conflict = organization.conflict === true
  const bucketUnit = (unit: string) => {
    switch (unit) {
      case 'credits':
        return t('credits')
      case 'core_hours':
        return t('core hours')
      default:
        return unit
    }
  }
  const bucketLabel = (label: string) => {
    switch (label) {
      case 'CNB credits':
        return t('CNB credits')
      case 'Development core hours':
        return t('Development core hours')
      case 'CI core hours':
        return t('CI core hours')
      default:
        return label
    }
  }
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  let quotaContent = (
    <p className='text-muted-foreground'>{t('Quota has not been fetched')}</p>
  )
  if (organization.quota_state === 'error') {
    quotaContent = (
      <p role='alert' className='text-destructive'>
        {t('Failed to fetch quota')}
      </p>
    )
  } else if (
    organization.quota_state === 'known' ||
    organization.quota_state === 'partial'
  ) {
    quotaContent = buckets.length ? (
      <div className='space-y-3'>
        {buckets.map((bucket) => {
          const label = bucketLabel(bucket.label)
          const unit = bucketUnit(bucket.unit)
          const unknown =
            bucket.state === 'unknown' ||
            bucket.state === 'partial' ||
            bucket.total == null
          let progressValue: number | null = null
          if (!unknown) {
            progressValue =
              bucket.total != null && bucket.total > 0 && bucket.used != null
                ? Math.min(100, Math.max(0, (bucket.used / bucket.total) * 100))
                : 0
          }
          const remaining = bucket.remaining
          return (
            <div key={bucket.id} className='space-y-2'>
              <div role='group' aria-label={label} className='space-y-1'>
                <div className='flex flex-wrap justify-between gap-x-2'>
                  <span>{label}</span>
                  {unknown ? (
                    <span className='text-muted-foreground'>
                      {t('Quota is unknown')}
                    </span>
                  ) : (
                    <span className='tabular-nums'>
                      {remaining != null
                        ? `${formatNumber(remaining, locale)} ${unit}`
                        : '-'}
                    </span>
                  )}
                </div>
                {progressValue !== null && (
                  <Progress aria-label={label} value={progressValue} />
                )}
              </div>
              {bucket.state === 'partial' ? (
                <p className='text-muted-foreground text-xs'>
                  {t('Partial quota data')}
                </p>
              ) : null}
              {bucket.kind === 'rolling_percent' && bucket.reset_at ? (
                <p className='text-muted-foreground text-xs'>
                  {t('Reset at:')} {formatTimestampToDate(bucket.reset_at)}
                </p>
              ) : null}
            </div>
          )
        })}
      </div>
    ) : (
      <p className='text-muted-foreground'>{t('Quota is unknown')}</p>
    )
  }

  return (
    <div className='min-w-0 space-y-4'>
      <section
        aria-label={t('Workspace endpoint')}
        className='min-w-0 space-y-1'
      >
        <h3 className='font-medium'>{t('Workspace endpoint')}</h3>
        {organization.endpoint ? (
          <div className='flex min-w-0 items-start gap-1'>
            <code className='min-w-0 break-all'>{organization.endpoint}</code>
            <CopyButton
              value={organization.endpoint}
              aria-label={t('Copy workspace endpoint')}
            />
          </div>
        ) : (
          <p className='text-muted-foreground'>{t('Not configured')}</p>
        )}
        <p className='text-muted-foreground break-words'>
          {t('Upstream mode')}: {t(organization.upstream_mode)}
        </p>
      </section>

      <section aria-label={t('Organization quota')} className='space-y-2'>
        <h3 className='font-medium'>{t('Organization quota')}</h3>
        {quotaContent}
        <Button
          size='sm'
          variant='outline'
          disabled={conflict || busyAction !== ''}
          onClick={() =>
            void runAction('quota', (signal) =>
              refreshCNBOrganizationQuota(organization.id, signal)
            )
          }
        >
          {busyAction === 'quota' ? t('Loading...') : t('Refresh quota')}
        </Button>
      </section>

      <section aria-label={t('Workspace integration')} className='space-y-2'>
        <h3 className='font-medium'>{t('Workspace integration')}</h3>
        {conflict ? (
          <p role='alert' className='text-destructive text-sm'>
            {t('Cannot rotate this token for a conflicting organization.')}
          </p>
        ) : null}
        <div className='space-y-1'>
          <p className='text-muted-foreground'>{t('Callback API URL')}</p>
          <div className='flex min-w-0 items-start gap-1'>
            <code className='min-w-0 break-all'>{props.callbackURL}</code>
            <CopyButton
              value={props.callbackURL}
              aria-label={t('Copy callback URL')}
            />
          </div>
        </div>
        <div className='space-y-1'>
          <p className='text-muted-foreground'>{t('Registration token')}</p>
          <div className='flex min-w-0 items-center gap-1'>
            <code
              className='min-w-0 break-all'
              data-testid='registration-token-mask'
            >
              {organization.registration_token_configured
                ? organization.registration_token_masked || '••••••••'
                : t('Not configured')}
            </code>
            <Button
              size='icon'
              variant='ghost'
              aria-label={t('Rotate registration token')}
              disabled={conflict || busyAction !== '' || rotationPending}
              onClick={() => setRotateConfirmOpen(true)}
            >
              <span aria-hidden='true'>↻</span>
            </Button>
          </div>
        </div>
        {organization.registration_token_configured ? (
          <p className='text-muted-foreground text-xs'>
            {t(
              'Rotate the registration token to create a copyable workspace snippet.'
            )}
          </p>
        ) : (
          <p className='text-muted-foreground text-xs'>{t('Not configured')}</p>
        )}
        <div className='flex flex-wrap items-center gap-2'>
          <code className='max-w-full text-xs break-all whitespace-pre-wrap'>
            {registrationEnvironment(props.callbackURL, '')}
          </code>
          <CopyButton
            value={registrationEnvironment(props.callbackURL, '')}
            variant='outline'
            size='sm'
            aria-label={t('Copy environment snippet')}
          >
            {t('Copy environment snippet')}
          </CopyButton>
        </div>
      </section>

      <dl className='grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-xs'>
        <dt className='text-muted-foreground'>{t('Last registered')}</dt>
        <dd className='text-end tabular-nums'>
          {organization.registered_at
            ? formatTimestampToDate(organization.registered_at)
            : '-'}
        </dd>
        <dt className='text-muted-foreground'>{t('Last probed')}</dt>
        <dd className='text-end tabular-nums'>
          {organization.probed_at
            ? formatTimestampToDate(organization.probed_at)
            : '-'}
        </dd>
      </dl>

      {organization.conflict && organization.account_ids?.length ? (
        <p className='text-muted-foreground text-xs'>
          {t('Accounts in this organization')}:{' '}
          {organization.account_ids.join(', ')}
        </p>
      ) : null}

      <div className='flex flex-wrap gap-2'>
        <Button
          size='sm'
          variant='outline'
          disabled={conflict || busyAction !== ''}
          onClick={() =>
            void runAction('probe', (signal) =>
              probeCNBWorkspace(organization.id, signal)
            )
          }
        >
          {busyAction === 'probe' ? t('Loading...') : t('Probe workspace')}
        </Button>
        <Button
          size='sm'
          variant='outline'
          disabled={conflict || busyAction !== ''}
          aria-label={
            organization.enabled
              ? t('Disable organization')
              : t('Enable organization')
          }
          onClick={() =>
            void runAction('enabled', (signal) =>
              setCNBOrganizationEnabled(
                organization.id,
                !organization.enabled,
                signal
              )
            )
          }
        >
          {organization.enabled
            ? t('Disable organization')
            : t('Enable organization')}
        </Button>
        {!props.hideFooterActions && props.onEdit && (
          <Button
            size='sm'
            variant='outline'
            disabled={conflict || busyAction !== ''}
            onClick={() => props.onEdit?.(organization)}
          >
            {t('Edit')}
          </Button>
        )}
        {!props.hideFooterActions && props.onDelete && (
          <Button
            size='sm'
            variant='destructive'
            disabled={conflict || busyAction !== ''}
            onClick={() => props.onDelete?.(organization)}
          >
            {t('Delete')}
          </Button>
        )}
      </div>

      <ConfirmDialog
        open={rotateConfirmOpen}
        onOpenChange={(open) => {
          if (!rotationPending) setRotateConfirmOpen(open)
        }}
        title={t('Rotate registration token')}
        desc={t(
          'This replaces the current registration token. The old token stops working immediately.'
        )}
        confirmText={t('Rotate token')}
        isLoading={rotationPending}
        handleConfirm={() => void rotateToken()}
      />
      <Dialog
        open={rotatedToken !== ''}
        title={t('Registration token rotated')}
        description={t('Copy this token now. It will not be shown again.')}
        showCloseButton={false}
        onOpenChange={(open) => {
          if (!open) setRotatedToken('')
        }}
        footer={
          <Button onClick={() => setRotatedToken('')}>{t('Close')}</Button>
        }
      >
        <div className='space-y-3'>
          <p className='text-muted-foreground text-sm'>
            {t('The old registration token is no longer valid.')}
          </p>
          <div className='flex min-w-0 items-start gap-2'>
            <code className='bg-muted min-w-0 flex-1 rounded-md p-2 break-all select-all'>
              {rotatedToken}
            </code>
            <CopyButton
              value={rotatedToken}
              aria-label={t('Copy registration token')}
            />
          </div>
          <pre className='bg-muted max-w-full overflow-x-auto rounded-md p-2 text-xs break-all whitespace-pre-wrap'>
            {registrationEnvironment(props.callbackURL, rotatedToken)}
          </pre>
          <CopyButton
            value={snippet}
            variant='outline'
            size='sm'
            aria-label={t('Copy environment snippet')}
          >
            {t('Copy environment snippet')}
          </CopyButton>
        </div>
      </Dialog>
    </div>
  )
}
