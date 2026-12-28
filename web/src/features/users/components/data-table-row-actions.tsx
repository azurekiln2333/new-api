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
import type { Row } from '@tanstack/react-table'
import {
  Pencil,
  Trash2,
  Power,
  PowerOff,
  ArrowUp,
  ArrowDown,
  KeyRound,
  ShieldAlert,
  Link2,
  CreditCard,
} from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { DataTableRowActionMenu } from '@/components/data-table/core/row-action-menu'
import { RowIconActionButton } from '@/components/data-table/core/row-icon-actions'
import { Button } from '@/components/ui/button'
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
} from '@/components/ui/dropdown-menu'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import type { AdminUserManageAction } from '@/features/auth/secure-verification'
import { UserSubscriptionsDialog } from '@/features/subscriptions/components/dialogs/user-subscriptions-dialog'
import { canManageUserTarget, hasPermission } from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE, isAdminRole } from '@/lib/roles'
import { AuthOperationError } from '@/lib/secure-verification'
import { useAuthStore } from '@/stores/auth-store'

import { manageUser, resetUserPasskey, resetUserTwoFA } from '../api'
import {
  USER_STATUS,
  USER_ROLE,
  ERROR_MESSAGES,
  isUserDeleted,
} from '../constants'
import { getUserActionMessage } from '../lib'
import type { User } from '../types'
import { UserBindingDialog } from './dialogs/user-binding-dialog'
import { useUsers } from './users-provider'

const MANAGE_ACTION_TITLES = {
  promote: 'Verify to promote user',
  demote: 'Verify to demote user',
}

interface DataTableRowActionsProps {
  row: Row<User>
}

export function DataTableRowActions({ row }: DataTableRowActionsProps) {
  const { t } = useTranslation()
  const user = row.original
  const {
    setOpen,
    setCurrentRow,
    triggerRefresh,
    requestVerification,
    verificationActive,
  } = useUsers()
  const [resetPasskeyOpen, setResetPasskeyOpen] = useState(false)
  const [resetTwoFAOpen, setResetTwoFAOpen] = useState(false)
  const [bindingDialogOpen, setBindingDialogOpen] = useState(false)
  const [subscriptionsDialogOpen, setSubscriptionsDialogOpen] = useState(false)
  const [managingStatus, setManagingStatus] = useState(false)

  const handleEdit = () => {
    setCurrentRow(user)
    setOpen('update')
  }

  const handleDelete = () => {
    setCurrentRow(user)
    setOpen('delete')
  }

  const handleManage = async (action: AdminUserManageAction) => {
    setManagingStatus(true)
    try {
      let proofToken: string | undefined
      if (action === 'promote' || action === 'demote') {
        const proof = await requestVerification({
          scope: 'admin.user.manage',
          context: { user_id: user.id, action },
          title: t(MANAGE_ACTION_TITLES[action]),
          description: t(
            'Confirm your identity before changing the account {{username}}.',
            { username: user.username }
          ),
        })
        if (!proof) return
        proofToken = proof.proof_token
      }
      const result = await manageUser(user.id, action, proofToken)
      if (result.success) {
        toast.success(t(getUserActionMessage(action)))
        triggerRefresh()
      } else {
        handleServerError(result, t('Failed to {{action}} user', { action }))
      }
    } catch (error) {
      handleServerError(
        AuthOperationError.from(error),
        t(ERROR_MESSAGES.UNEXPECTED)
      )
    } finally {
      setManagingStatus(false)
    }
  }

  const handleResetPasskey = async () => {
    try {
      const proof = await requestVerification({
        scope: 'admin.user.passkey.reset',
        context: { user_id: user.id },
        title: t('Verify to reset Passkey'),
        description: t(
          'Confirm your identity before changing the account {{username}}.',
          { username: user.username }
        ),
      })
      if (!proof) return
      const result = await resetUserPasskey(user.id, proof.proof_token)
      if (result.success) {
        toast.success(t('Passkey reset successfully'))
        triggerRefresh()
      } else {
        handleServerError(result, t('Failed to reset Passkey'))
      }
    } catch (error) {
      handleServerError(
        AuthOperationError.from(error),
        t(ERROR_MESSAGES.UNEXPECTED)
      )
    } finally {
      setResetPasskeyOpen(false)
    }
  }

  const handleResetTwoFA = async () => {
    try {
      const proof = await requestVerification({
        scope: 'admin.user.2fa.disable',
        context: { user_id: user.id },
        title: t('Verify to reset 2FA'),
        description: t(
          'Confirm your identity before changing the account {{username}}.',
          { username: user.username }
        ),
      })
      if (!proof) return
      const result = await resetUserTwoFA(user.id, proof.proof_token)
      if (result.success) {
        toast.success(t('Two-factor authentication reset'))
        triggerRefresh()
      } else {
        handleServerError(result, t('Failed to reset 2FA'))
      }
    } catch (error) {
      handleServerError(
        AuthOperationError.from(error),
        t(ERROR_MESSAGES.UNEXPECTED)
      )
    } finally {
      setResetTwoFAOpen(false)
    }
  }

  const actor = useAuthStore((state) => state.auth.user)
  const isSelf = !!actor && user.id === actor.id
  const canOperate = hasPermission(actor, 'user_admin', 'operate')
  // Root manages every row including its own (the pre-R97 behavior); other
  // administrators only get the edit entry on their own row, without the
  // destructive action menu.
  const canManageTarget =
    !!actor &&
    (canManageUserTarget(actor.role, user.role) ||
      (isSelf && actor.role === ROLE.SUPER_ADMIN))
  const canEditRow = canOperate && (canManageTarget || isSelf)
  const canManageSensitive =
    hasPermission(actor, 'user_admin', 'sensitive_write') && canManageTarget
  const canManageSubscriptions = hasPermission(actor, 'subscription', 'write')
  const canManageBindings = canManageSensitive
  const canManageStatus = canOperate && canManageTarget
  const canChangeRole = actor?.role === ROLE.SUPER_ADMIN && user.id !== actor.id
  const isDisabled = user.status === USER_STATUS.DISABLED
  const isAdmin = isAdminRole(user.role)
  const isRoot = user.role === USER_ROLE.ROOT

  if (isUserDeleted(user)) {
    return null
  }

  if (!canManageTarget && !isSelf) return null

  return (
    <div className='-ml-1.5 flex items-center gap-1'>
      {canEditRow && (
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                variant='ghost'
                size='icon-sm'
                onClick={handleEdit}
                aria-label={t('Edit')}
              />
            }
          >
            <Pencil />
          </TooltipTrigger>
          <TooltipContent>{t('Edit')}</TooltipContent>
        </Tooltip>
      )}

      {canManageStatus &&
        (isDisabled ? (
          <RowIconActionButton
            label={t('Enable')}
            icon={<Power aria-hidden='true' />}
            loading={managingStatus}
            className='text-emerald-600 hover:text-emerald-600 dark:text-emerald-400 dark:hover:text-emerald-400'
            onClick={() => void handleManage('enable')}
          />
        ) : (
          <RowIconActionButton
            label={t('Disable')}
            icon={<PowerOff aria-hidden='true' />}
            loading={managingStatus}
            disabled={isRoot}
            className='text-destructive hover:text-destructive'
            onClick={() => void handleManage('disable')}
          />
        ))}

      {canManageTarget && (
        <DataTableRowActionMenu
          ariaLabel={t('Open menu')}
          contentClassName='w-48'
        >
          {canChangeRole && isAdmin && !isRoot && (
            <DropdownMenuItem onClick={() => void handleManage('demote')}>
              {t('Demote')}
              <DropdownMenuShortcut>
                <ArrowDown size={16} />
              </DropdownMenuShortcut>
            </DropdownMenuItem>
          )}

          {canChangeRole && !isAdmin && (
            <DropdownMenuItem onClick={() => void handleManage('promote')}>
              {t('Promote')}
              <DropdownMenuShortcut>
                <ArrowUp size={16} />
              </DropdownMenuShortcut>
            </DropdownMenuItem>
          )}

          {canManageBindings && (
            <DropdownMenuItem
              onSelect={(event) => {
                event.preventDefault()
                setBindingDialogOpen(true)
              }}
            >
              {t('Manage Bindings')}
              <DropdownMenuShortcut>
                <Link2 size={16} />
              </DropdownMenuShortcut>
            </DropdownMenuItem>
          )}

          {canManageSubscriptions && (
            <DropdownMenuItem
              onSelect={(event) => {
                event.preventDefault()
                setSubscriptionsDialogOpen(true)
              }}
            >
              {t('Manage Subscriptions')}
              <DropdownMenuShortcut>
                <CreditCard size={16} />
              </DropdownMenuShortcut>
            </DropdownMenuItem>
          )}

          {canManageSensitive && <DropdownMenuSeparator />}

          {canManageSensitive && (
            <DropdownMenuItem
              onSelect={(event) => {
                event.preventDefault()
                setResetPasskeyOpen(true)
              }}
              disabled={isRoot}
            >
              {t('Reset Passkey')}
              <DropdownMenuShortcut>
                <KeyRound size={16} />
              </DropdownMenuShortcut>
            </DropdownMenuItem>
          )}

          {canManageSensitive && (
            <DropdownMenuItem
              onSelect={(event) => {
                event.preventDefault()
                setResetTwoFAOpen(true)
              }}
              disabled={isRoot}
            >
              {t('Reset 2FA')}
              <DropdownMenuShortcut>
                <ShieldAlert size={16} />
              </DropdownMenuShortcut>
            </DropdownMenuItem>
          )}

          {canManageSensitive && <DropdownMenuSeparator />}

          {canManageSensitive && (
            <DropdownMenuItem
              onClick={handleDelete}
              className='text-destructive focus:text-destructive'
              disabled={isRoot}
            >
              {t('Delete')}
              <DropdownMenuShortcut>
                <Trash2 size={16} />
              </DropdownMenuShortcut>
            </DropdownMenuItem>
          )}
        </DataTableRowActionMenu>
      )}

      <ConfirmDialog
        open={resetPasskeyOpen && !verificationActive}
        onOpenChange={setResetPasskeyOpen}
        title={t('Reset Passkey')}
        desc={t(
          'Reset Passkey for {{username}}? The user will need to register a new Passkey before using passwordless login.',
          { username: user.username }
        )}
        confirmText={t('Reset Passkey')}
        handleConfirm={handleResetPasskey}
      />

      <ConfirmDialog
        open={resetTwoFAOpen && !verificationActive}
        onOpenChange={setResetTwoFAOpen}
        title={t('Reset Two-Factor Authentication')}
        desc={t(
          'Reset 2FA for {{username}}? The user must set up 2FA again to continue using it.',
          { username: user.username }
        )}
        confirmText={t('Reset 2FA')}
        handleConfirm={handleResetTwoFA}
      />

      <UserBindingDialog
        open={bindingDialogOpen && canManageBindings}
        onOpenChange={setBindingDialogOpen}
        userId={user.id}
        onUnbindSuccess={triggerRefresh}
      />

      <UserSubscriptionsDialog
        open={subscriptionsDialogOpen && canManageSubscriptions}
        onOpenChange={setSubscriptionsDialogOpen}
        user={{ id: user.id, username: user.username }}
        onSuccess={triggerRefresh}
      />
    </div>
  )
}
