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
import {
  Loader2,
  MoreHorizontal,
  Power,
  PowerOff,
  RotateCcw,
  Trash2,
  Wallet,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { DataTableRowActionMenu } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import {
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
} from '@/components/ui/dropdown-menu'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import type { KeyStatus, MultiKeyConfirmAction } from '../../types'

type MultiKeyTableRowActionsProps = {
  keyStatus: KeyStatus
  canOperate: boolean
  canManage: boolean
  /** Only an active ledger and current allocation identity allow mutations. */
  quotaAvailable: boolean
  onAction: (action: MultiKeyConfirmAction) => void
  isPowerPending?: boolean
  onEditModels: (keyStatus: KeyStatus) => void
  onEditKey?: (keyStatus: KeyStatus) => void
  onEditMapping?: (keyStatus: KeyStatus) => void
  onEditConcurrency?: (keyStatus: KeyStatus) => void
  onEditRouting?: (keyStatus: KeyStatus) => void
  onEditName?: (keyStatus: KeyStatus) => void
  onEditRemark?: (keyStatus: KeyStatus) => void
  onEditUser: (keyStatus: KeyStatus) => void
  onUnbind: (keyStatus: KeyStatus) => void
  onEditQuota: (keyStatus: KeyStatus) => void
  onResetQuota: (keyStatus: KeyStatus) => void
}

function DisabledMenuHint(props: { hint?: string; show: boolean }) {
  if (!props.show || !props.hint) return null
  return (
    <DropdownMenuItem disabled className='text-xs normal-case'>
      {props.hint}
    </DropdownMenuItem>
  )
}

export function MultiKeyTableRowActions(props: MultiKeyTableRowActionsProps) {
  const { t } = useTranslation()
  const keyStatus = props.keyStatus
  const isEnabled = keyStatus.status === 1
  let powerIcon = isEnabled ? (
    <PowerOff className='size-4' aria-hidden />
  ) : (
    <Power className='size-4' aria-hidden />
  )
  if (props.isPowerPending) {
    powerIcon = <Loader2 className='size-4 animate-spin' aria-hidden />
  }
  const noPermissionTitle = props.canManage
    ? undefined
    : t('No permission to perform this action')
  const usedQuota = keyStatus.quota?.period_used_quota ?? 0
  const canInspectQuota =
    props.quotaAvailable ||
    (!!keyStatus.id &&
      keyStatus.rev != null &&
      keyStatus.quota?.ledger_enabled === false)
  const canResetQuota = props.canManage && props.quotaAvailable && usedQuota > 0
  let resetTitle = t('Reset used amount')
  if (!props.canManage) resetTitle = t('No permission to perform this action')
  else if (keyStatus.quota?.ledger_enabled === false) {
    resetTitle = t('Channel budget accounting is not enabled')
  } else if (!props.quotaAvailable) {
    resetTitle = t('Per-key budget is not available yet')
  } else if (usedQuota <= 0) resetTitle = t('No used amount to reset')
  let unbindLabel = t('Bind User')
  if (keyStatus.user_id) {
    unbindLabel = t('Unbind')
  }
  const quotaTitle =
    noPermissionTitle ??
    (props.quotaAvailable
      ? t('Set Quota')
      : t('Per-key budget is not available yet'))
  const editKeyDisabled =
    !props.canManage ||
    !keyStatus.id ||
    !/^[1-9]\d*$/.test(keyStatus.id) ||
    !keyStatus.rev
  const editRoutingDisabled =
    !props.canManage ||
    !/^[1-9]\d*$/.test(keyStatus.id ?? '') ||
    !Number.isSafeInteger(keyStatus.rev) ||
    (keyStatus.rev ?? 0) < 1

  return (
    <div className='-ml-1.5 flex min-w-0 flex-nowrap items-center gap-1'>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              disabled={!props.canOperate || props.isPowerPending}
              aria-busy={props.isPowerPending || undefined}
              aria-label={isEnabled ? t('Disable') : t('Enable')}
              className={
                isEnabled
                  ? 'text-destructive hover:text-destructive shrink-0'
                  : 'text-success hover:text-success shrink-0'
              }
              onClick={() => {
                if (!props.canOperate || props.isPowerPending) return
                props.onAction({
                  type: isEnabled ? 'disable' : 'enable',
                  keyIndex: keyStatus.index,
                  keyEntryId: keyStatus.id,
                  expectedRev: keyStatus.rev,
                })
              }}
            />
          }
        >
          {powerIcon}
        </TooltipTrigger>
        <TooltipContent>
          {isEnabled ? t('Disable') : t('Enable')}
        </TooltipContent>
      </Tooltip>
      <DataTableRowActionMenu
        ariaLabel={t('Open menu')}
        modal={false}
        trigger={
          <Button
            variant='ghost'
            size='icon-sm'
            className='data-popup-open:bg-muted shrink-0'
          >
            <MoreHorizontal className='size-4' aria-hidden />
          </Button>
        }
      >
        <DropdownMenuGroup>
          {props.onEditKey ? (
            <>
              <DropdownMenuItem
                disabled={editKeyDisabled}
                title={noPermissionTitle}
                onClick={() => {
                  if (editKeyDisabled) return
                  props.onEditKey?.(keyStatus)
                }}
              >
                {t('Edit')}
              </DropdownMenuItem>
              <DisabledMenuHint
                hint={noPermissionTitle}
                show={editKeyDisabled}
              />
            </>
          ) : (
            <>
              <DropdownMenuItem
                onClick={() => {
                  if (!props.canManage) return
                  props.onEditModels(keyStatus)
                }}
                disabled={!props.canManage}
                title={noPermissionTitle}
              >
                {t('Set Models')}
              </DropdownMenuItem>
              <DisabledMenuHint
                hint={noPermissionTitle}
                show={!props.canManage}
              />
            </>
          )}
          {props.onEditMapping && (
            <>
              <DropdownMenuItem
                disabled={!props.canManage || !keyStatus.id || !keyStatus.rev}
                title={noPermissionTitle}
                onClick={() => {
                  if (!props.canManage || !keyStatus.id || !keyStatus.rev) {
                    return
                  }
                  props.onEditMapping?.(keyStatus)
                }}
              >
                {t('Model Mapping')}
              </DropdownMenuItem>
              <DisabledMenuHint
                hint={noPermissionTitle}
                show={!props.canManage}
              />
            </>
          )}
          {props.onEditRouting && (
            <>
              <DropdownMenuItem
                disabled={editRoutingDisabled}
                title={noPermissionTitle}
                onClick={() => {
                  if (editRoutingDisabled) return
                  props.onEditRouting?.(keyStatus)
                }}
              >
                {t('Edit Key routing')}
              </DropdownMenuItem>
              <DisabledMenuHint
                hint={noPermissionTitle}
                show={editRoutingDisabled}
              />
            </>
          )}
          {!props.onEditKey && props.onEditConcurrency && (
            <>
              <DropdownMenuItem
                disabled={!props.canManage || !keyStatus.id || !keyStatus.rev}
                title={noPermissionTitle}
                onClick={() => {
                  if (!props.canManage || !keyStatus.id || !keyStatus.rev) {
                    return
                  }
                  props.onEditConcurrency?.(keyStatus)
                }}
              >
                {t('Key concurrency limit')}
              </DropdownMenuItem>
              <DisabledMenuHint
                hint={noPermissionTitle}
                show={!props.canManage}
              />
            </>
          )}
          {!props.onEditKey && props.onEditName && (
            <>
              <DropdownMenuItem
                disabled={!props.canManage || !keyStatus.id || !keyStatus.rev}
                title={noPermissionTitle}
                onClick={() => {
                  if (!props.canManage || !keyStatus.id || !keyStatus.rev) {
                    return
                  }
                  props.onEditName?.(keyStatus)
                }}
              >
                {t('Name')}
              </DropdownMenuItem>
              <DisabledMenuHint
                hint={noPermissionTitle}
                show={!props.canManage}
              />
            </>
          )}
          {!props.onEditKey && props.onEditRemark && (
            <>
              <DropdownMenuItem
                disabled={!props.canManage || !keyStatus.id || !keyStatus.rev}
                title={noPermissionTitle}
                onClick={() => {
                  if (!props.canManage || !keyStatus.id || !keyStatus.rev) {
                    return
                  }
                  props.onEditRemark?.(keyStatus)
                }}
              >
                {t('Remark')}
              </DropdownMenuItem>
              <DisabledMenuHint
                hint={noPermissionTitle}
                show={!props.canManage}
              />
            </>
          )}
          <DropdownMenuItem
            onClick={() => {
              if (!props.canManage) return
              if (keyStatus.user_id) props.onUnbind(keyStatus)
              else props.onEditUser(keyStatus)
            }}
            disabled={!props.canManage}
            title={noPermissionTitle}
          >
            {unbindLabel}
          </DropdownMenuItem>
          <DisabledMenuHint hint={noPermissionTitle} show={!props.canManage} />
        </DropdownMenuGroup>
        <DropdownMenuSeparator />
        <DropdownMenuGroup>
          <DropdownMenuItem
            variant='destructive'
            disabled={!props.canManage}
            title={noPermissionTitle}
            onClick={() => {
              if (!props.canManage) return
              props.onAction({
                type: 'delete',
                keyIndex: keyStatus.index,
                keyEntryId: keyStatus.id,
                expectedRev: keyStatus.rev,
              })
            }}
          >
            {t('Delete')}
            <Trash2 className='size-4' aria-hidden />
          </DropdownMenuItem>
          <DisabledMenuHint hint={noPermissionTitle} show={!props.canManage} />
        </DropdownMenuGroup>
      </DataTableRowActionMenu>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              className='shrink-0 disabled:pointer-events-auto'
              focusableWhenDisabled
              onClick={() => {
                if (!props.canManage || !canInspectQuota) return
                props.onEditQuota(keyStatus)
              }}
              disabled={!props.canManage || !canInspectQuota}
              aria-disabled={!props.canManage || !canInspectQuota || undefined}
              aria-description={
                !props.canManage || !canInspectQuota ? quotaTitle : undefined
              }
              title={quotaTitle}
              aria-label={t('Set Quota')}
            >
              <Wallet className='size-4' aria-hidden />
            </Button>
          }
        />
        <TooltipContent>{quotaTitle}</TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              className='shrink-0 disabled:pointer-events-auto aria-disabled:opacity-50'
              focusableWhenDisabled
              onClick={() => {
                if (!canResetQuota) return
                props.onResetQuota(keyStatus)
              }}
              disabled={!canResetQuota}
              aria-description={canResetQuota ? undefined : resetTitle}
              title={resetTitle}
              aria-label={t('Reset used amount')}
            />
          }
        >
          <RotateCcw className='size-4' aria-hidden />
        </TooltipTrigger>
        <TooltipContent role='tooltip'>{resetTitle}</TooltipContent>
      </Tooltip>
    </div>
  )
}
