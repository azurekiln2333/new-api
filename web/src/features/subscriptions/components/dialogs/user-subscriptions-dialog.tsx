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
import { Ban, Plus, RotateCcw, Trash2 } from 'lucide-react'
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  DataTableRowActionMenu,
  StaticDataTable,
} from '@/components/data-table'
import {
  sideDrawerContentClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { ErrorState } from '@/components/error-state'
import { StatusBadge } from '@/components/status-badge'
import { TableId } from '@/components/table-id'
import { Button } from '@/components/ui/button'
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
} from '@/components/ui/dropdown-menu'
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
  SheetDescription,
} from '@/components/ui/sheet'
import { Switch } from '@/components/ui/switch'
import { canManageUserTarget } from '@/lib/admin-permissions'
import { formatQuota } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import {
  createServerError,
  getServerErrorMessage,
  getServerMessage,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  assertSubscriptionAdminIdentity,
  createUserSubscription,
  deleteUserSubscription,
  getAdminPlans,
  getSubscriptionAdminIdentity,
  getUserSubscriptions,
  invalidateUserSubscription,
  isSubscriptionAdminIdentityCurrent,
  resetUserSubscriptionsByPlan,
} from '../../api'
import { formatTimestamp } from '../../lib'
import type { PlanRecord, UserSubscriptionRecord } from '../../types'
import { SubscriptionGrantFields } from './subscription-grant-fields'

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
  user: { id: number; username?: string; role?: number } | null
  onSuccess?: () => void
}

function SubscriptionStatusBadge(props: {
  sub: UserSubscriptionRecord['subscription']
  t: (key: string) => string
}) {
  // eslint-disable-next-line react-hooks/purity
  const now = Date.now() / 1000
  const isExpired = (props.sub.end_time || 0) > 0 && props.sub.end_time < now
  const isActive = props.sub.status === 'active' && !isExpired
  if (isActive) {
    return (
      <StatusBadge
        label={props.t('Active')}
        variant='success'
        copyable={false}
      />
    )
  }
  if (props.sub.status === 'cancelled') {
    return (
      <StatusBadge
        label={props.t('Invalidated')}
        variant='neutral'
        copyable={false}
      />
    )
  }
  return (
    <StatusBadge
      label={props.t('Expired')}
      variant='neutral'
      copyable={false}
    />
  )
}

export function UserSubscriptionsDialog(props: Props) {
  const actor = useAuthStore((state) => state.auth.user)
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const identity = getSubscriptionAdminIdentity(actor, sessionID)
  if (!props.open || !props.user?.id || !identity) {
    return null
  }
  return (
    <UserSubscriptionsHost
      key={JSON.stringify([identity, props.user.id])}
      {...props}
      identity={identity}
    />
  )
}

function UserSubscriptionsHost(props: Props & { identity: string }) {
  const { t } = useTranslation()
  const actor = useAuthStore((state) => state.auth.user)
  const mounted = useRef(true)
  const activeRead = useRef<AbortController | null>(null)
  const writePending = useRef(false)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [actionPending, setActionPending] = useState(false)
  const [loading, setLoading] = useState(true)
  const [creating, setCreating] = useState(false)
  const [plans, setPlans] = useState<PlanRecord[]>([])
  const [subs, setSubs] = useState<UserSubscriptionRecord[]>([])
  const [selectedPlanId, setSelectedPlanId] = useState<string>('')
  const [deductBalance, setDeductBalance] = useState(false)
  const [resetting, setResetting] = useState(false)
  const [advanceResetTime, setAdvanceResetTime] = useState(true)
  const [resetAction, setResetAction] = useState<{
    planId: number
    planTitle: string
  } | null>(null)
  const [confirmAction, setConfirmAction] = useState<{
    type: 'invalidate' | 'delete'
    subId: number
  } | null>(null)

  const selectedPlan = plans.find(
    (record) => String(record.plan.id) === selectedPlanId
  )?.plan
  const busy = creating || resetting || actionPending
  // The server enforces the same rule: a non-root administrator manages only
  // strictly lower tiers, while root also covers its own row.
  const actorRole = actor?.role
  const targetRole = props.user?.role
  const canManageTarget =
    canManageUserTarget(actorRole, targetRole) ||
    (props.user?.id === actor?.id && actorRole === ROLE.SUPER_ADMIN)
  const manageDeniedReason = t(
    'You can only manage subscriptions of users below your own administrator level'
  )
  const isCurrentOwner = useCallback(
    () => mounted.current && isSubscriptionAdminIdentityCurrent(props.identity),
    [props.identity]
  )
  const assertCurrentOwner = useCallback(() => {
    if (!mounted.current) {
      throw new DOMException('Aborted', 'AbortError')
    }
    assertSubscriptionAdminIdentity(props.identity)
  }, [props.identity])
  useLayoutEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      activeRead.current?.abort()
    }
  }, [])
  const planTitleMap = useMemo(() => {
    const map = new Map<number, string>()
    plans.forEach((p) => {
      if (p.plan.id) {
        map.set(p.plan.id, p.plan.title || `#${p.plan.id}`)
      }
    })
    return map
  }, [plans])

  const loadData = useCallback(async () => {
    if (!props.user?.id || !isCurrentOwner()) {
      return
    }
    activeRead.current?.abort()
    const controller = new AbortController()
    activeRead.current = controller
    setLoading(true)
    setLoadError(null)
    try {
      const [plansRes, subsRes] = await Promise.all([
        getAdminPlans(controller.signal),
        getUserSubscriptions(props.user.id, controller.signal),
      ])
      controller.signal.throwIfAborted()
      assertCurrentOwner()
      if (activeRead.current !== controller) {
        return
      }
      if (!plansRes.success || !Array.isArray(plansRes.data)) {
        throw createServerError(plansRes, t('Loading failed'))
      }
      if (!subsRes.success || !Array.isArray(subsRes.data)) {
        throw createServerError(subsRes, t('Loading failed'))
      }
      setPlans(plansRes.data)
      setSubs(subsRes.data)
    } catch (error) {
      if (
        !isCurrentOwner() ||
        controller.signal.aborted ||
        activeRead.current !== controller
      ) {
        return
      }
      setLoadError(getServerErrorMessage(error, t('Loading failed')))
      controller.abort()
    } finally {
      if (isCurrentOwner() && activeRead.current === controller) {
        activeRead.current = null
        setLoading(false)
      }
    }
  }, [assertCurrentOwner, isCurrentOwner, props.user?.id, t])

  useEffect(() => {
    if (props.open && props.user?.id) {
      void loadData()
    }
  }, [props.open, props.user?.id, loadData])

  const handleCreate = async () => {
    if (writePending.current || loading || loadError || !isCurrentOwner()) {
      return
    }
    assertCurrentOwner()
    if (!props.user?.id || !selectedPlan) {
      toast.error(t('Please select a subscription plan'))
      return
    }
    writePending.current = true
    setCreating(true)
    try {
      const res = await createUserSubscription(
        props.user.id,
        {
          plan_id: selectedPlan.id,
          ...(deductBalance ? { deduct_balance: true } : {}),
        },
        assertCurrentOwner
      )
      assertCurrentOwner()
      if (res.success) {
        toast.success(getServerMessage(res.data) || t('Added successfully'))
        setSelectedPlanId('')
        await loadData()
        assertCurrentOwner()
        props.onSuccess?.()
      } else {
        handleServerError(res)
      }
    } catch (error) {
      if (isCurrentOwner()) {
        handleServerError(error, t('Request failed'))
      }
    } finally {
      if (isCurrentOwner()) {
        writePending.current = false
        setCreating(false)
      }
    }
  }

  const handleConfirmAction = async () => {
    if (
      !confirmAction ||
      writePending.current ||
      loading ||
      loadError ||
      !isCurrentOwner()
    ) {
      return
    }
    assertCurrentOwner()
    writePending.current = true
    setActionPending(true)
    try {
      const res =
        confirmAction.type === 'invalidate'
          ? await invalidateUserSubscription(
              confirmAction.subId,
              assertCurrentOwner
            )
          : await deleteUserSubscription(
              confirmAction.subId,
              assertCurrentOwner
            )
      assertCurrentOwner()
      if (res.success) {
        const fallback =
          confirmAction.type === 'invalidate'
            ? t('Has been invalidated')
            : t('Deleted')
        toast.success(getServerMessage(res.data) || fallback)
        await loadData()
        assertCurrentOwner()
        props.onSuccess?.()
      } else {
        handleServerError(res)
      }
    } catch (error) {
      if (isCurrentOwner()) {
        handleServerError(error, t('Operation failed'))
      }
    } finally {
      if (isCurrentOwner()) {
        writePending.current = false
        setActionPending(false)
        setConfirmAction(null)
      }
    }
  }

  const handleResetConfirm = async () => {
    if (
      !props.user?.id ||
      !resetAction ||
      writePending.current ||
      loading ||
      loadError ||
      !isCurrentOwner()
    ) {
      return
    }
    assertCurrentOwner()
    writePending.current = true
    setResetting(true)
    try {
      const res = await resetUserSubscriptionsByPlan(
        props.user.id,
        {
          plan_id: resetAction.planId,
          advance_reset_time: advanceResetTime,
        },
        assertCurrentOwner
      )
      assertCurrentOwner()
      if (res.success) {
        toast.success(
          t('Reset {{count}} active subscriptions', {
            count: res.data?.reset_count || 0,
          })
        )
        await loadData()
        assertCurrentOwner()
        props.onSuccess?.()
      } else {
        handleServerError(res)
      }
    } catch (error) {
      if (isCurrentOwner()) {
        handleServerError(error, t('Operation failed'))
      }
    } finally {
      if (isCurrentOwner()) {
        writePending.current = false
        setResetting(false)
        setResetAction(null)
      }
    }
  }

  return (
    <>
      <Sheet
        open={props.open}
        onOpenChange={(open) => {
          if (isCurrentOwner()) {
            props.onOpenChange(open)
          }
        }}
      >
        <SheetContent className={sideDrawerContentClassName('sm:max-w-2xl')}>
          <SheetHeader className={sideDrawerHeaderClassName()}>
            <SheetTitle>{t('User Subscription Management')}</SheetTitle>
            <SheetDescription className='min-w-0 [overflow-wrap:anywhere]'>
              {props.user?.username || '-'} (ID: {props.user?.id || '-'})
            </SheetDescription>
          </SheetHeader>

          <div className={sideDrawerFormClassName()}>
            {!canManageTarget && (
              <p className='text-muted-foreground rounded-md border px-3 py-2 text-sm'>
                {manageDeniedReason}
              </p>
            )}
            <SubscriptionGrantFields
              plans={plans}
              selectedPlanId={selectedPlanId}
              onPlanChange={setSelectedPlanId}
              deductBalance={deductBalance}
              onDeductBalanceChange={setDeductBalance}
              disabled={
                loading || busy || loadError !== null || !canManageTarget
              }
              action={
                <Button
                  onClick={handleCreate}
                  disabled={
                    loading ||
                    busy ||
                    loadError !== null ||
                    !selectedPlan ||
                    !canManageTarget
                  }
                >
                  <Plus className='mr-1 h-4 w-4' />
                  {t('Add subscription')}
                </Button>
              }
            />

            {loadError ? (
              <ErrorState
                description={loadError}
                onRetry={() => void loadData()}
              />
            ) : (
              <StaticDataTable
                data={loading ? [] : subs}
                getRowKey={(record) => record.subscription.id}
                emptyClassName={loading ? 'py-8' : 'text-muted-foreground py-8'}
                emptyContent={
                  loading ? t('Loading...') : t('No subscription records')
                }
                columns={[
                  {
                    id: 'id',
                    header: t('ID'),
                    cell: (record) => (
                      <TableId value={record.subscription.id} />
                    ),
                  },
                  {
                    id: 'plan',
                    header: t('Plan'),
                    cell: (record) => {
                      const sub = record.subscription

                      return (
                        <div className='min-w-0'>
                          <div className='font-medium [overflow-wrap:anywhere]'>
                            {planTitleMap.get(sub.plan_id) || `#${sub.plan_id}`}
                          </div>
                          <div className='text-muted-foreground text-sm'>
                            {t('Source')}: {sub.source || '-'}
                          </div>
                        </div>
                      )
                    },
                  },
                  {
                    id: 'status',
                    header: t('Status'),
                    cell: (record) => (
                      <SubscriptionStatusBadge
                        sub={record.subscription}
                        t={t}
                      />
                    ),
                  },
                  {
                    id: 'validity',
                    header: t('Validity'),
                    cell: (record) => {
                      const sub = record.subscription

                      return (
                        <div className='text-sm'>
                          <div>
                            {t('Start')}: {formatTimestamp(sub.start_time)}
                          </div>
                          <div>
                            {t('End')}: {formatTimestamp(sub.end_time)}
                          </div>
                        </div>
                      )
                    },
                  },
                  {
                    id: 'quota',
                    header: t('Total Quota'),
                    cell: (record) => {
                      const sub = record.subscription
                      const total = Number(sub.amount_total || 0)
                      const used = Number(sub.amount_used || 0)
                      return total > 0
                        ? `${formatQuota(used)}/${formatQuota(total)}`
                        : t('Unlimited')
                    },
                  },
                  {
                    id: 'actions',
                    header: t('Actions'),
                    className: 'text-right',
                    cellClassName: 'text-right',
                    cell: (record) => {
                      const sub = record.subscription
                      const now = Date.now() / 1000
                      const isExpired =
                        (sub.end_time || 0) > 0 && sub.end_time < now
                      const isActive = sub.status === 'active' && !isExpired

                      return (
                        <DataTableRowActionMenu ariaLabel={t('Actions')}>
                          <DropdownMenuItem
                            disabled={
                              !isActive ||
                              creating ||
                              resetting ||
                              actionPending ||
                              !canManageTarget
                            }
                            onClick={() => {
                              setAdvanceResetTime(true)
                              setResetAction({
                                planId: sub.plan_id,
                                planTitle:
                                  planTitleMap.get(sub.plan_id) ||
                                  `#${sub.plan_id}`,
                              })
                            }}
                          >
                            {t('Reset quota')}
                            <DropdownMenuShortcut>
                              <RotateCcw size={16} />
                            </DropdownMenuShortcut>
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            disabled={
                              !isActive ||
                              creating ||
                              resetting ||
                              actionPending ||
                              !canManageTarget
                            }
                            onClick={() =>
                              setConfirmAction({
                                type: 'invalidate',
                                subId: sub.id,
                              })
                            }
                          >
                            {t('Invalidate')}
                            <DropdownMenuShortcut>
                              <Ban size={16} />
                            </DropdownMenuShortcut>
                          </DropdownMenuItem>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem
                            variant='destructive'
                            disabled={
                              creating ||
                              resetting ||
                              actionPending ||
                              !canManageTarget
                            }
                            onClick={() =>
                              setConfirmAction({
                                type: 'delete',
                                subId: sub.id,
                              })
                            }
                          >
                            {t('Delete')}
                            <DropdownMenuShortcut>
                              <Trash2 size={16} />
                            </DropdownMenuShortcut>
                          </DropdownMenuItem>
                        </DataTableRowActionMenu>
                      )
                    },
                  },
                ]}
              />
            )}
          </div>
        </SheetContent>
      </Sheet>

      {confirmAction && (
        <ConfirmDialog
          open
          onOpenChange={(v) => {
            if (!v && !actionPending && isCurrentOwner()) {
              setConfirmAction(null)
            }
          }}
          title={
            confirmAction.type === 'invalidate'
              ? t('Confirm invalidate')
              : t('Confirm delete')
          }
          desc={
            confirmAction.type === 'invalidate'
              ? t(
                  'After invalidating, this subscription will be immediately deactivated. Historical records are not affected. Continue?'
                )
              : t(
                  'Deleting will permanently remove this subscription record (including benefit details). Continue?'
                )
          }
          handleConfirm={handleConfirmAction}
          isLoading={actionPending}
          disabled={loading || loadError !== null || creating || resetting}
          destructive={confirmAction.type === 'delete'}
        />
      )}

      {resetAction && (
        <ConfirmDialog
          open
          onOpenChange={(v) => {
            if (!v && !resetting && isCurrentOwner()) {
              setResetAction(null)
            }
          }}
          title={t('Reset subscription quota')}
          desc={t('Reset active {{plan}} subscriptions for this user?', {
            plan: resetAction.planTitle,
          })}
          confirmText={t('Reset quota')}
          handleConfirm={handleResetConfirm}
          isLoading={resetting}
          disabled={loading || loadError !== null || creating || actionPending}
        >
          <label className='flex items-center justify-between gap-3 rounded-md border px-3 py-2 text-sm'>
            <span>{t('Advance next reset time')}</span>
            <Switch
              checked={advanceResetTime}
              disabled={busy}
              onCheckedChange={(checked) => setAdvanceResetTime(!!checked)}
              aria-label={t('Advance next reset time')}
            />
          </label>
        </ConfirmDialog>
      )}
    </>
  )
}
