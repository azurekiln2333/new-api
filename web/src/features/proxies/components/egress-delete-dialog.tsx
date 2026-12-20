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
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  getServerErrorMessage,
  getServerErrorStatus,
} from '@/lib/server-error-message'

import {
  type EgressGroup,
  EGRESS_PROOF_ACTIONS,
  EgressIdError,
  deleteEgressGroup,
  proofIds,
} from '../egress-api'
import { useProxySession } from '../hooks/use-proxy-session'
import type { EgressConflictState } from './egress-group-mutate-dialog'

/**
 * DELETE /groups/:id?expected_revision=<rev>; bound groups answer 409. The
 * revision starts from the opened group and is only replaced from a freshly
 * loaded group after the admin explicitly confirms the conflict.
 */
export function DeleteEgressGroupDialog(props: {
  group: EgressGroup
  /** Freshly loaded groups (after a conflict reload). */
  groups?: EgressGroup[]
  /** Revision to send as expected_revision; defaults to group.revision. */
  expectedRevision?: number
  onExpectedRevisionChange?: (revision: number) => void
  /** Raised with the revision each delete sends (see EgressGroupMutateDialog). */
  onRevisionSubmit?: (revision: number) => void
  /** Parent-driven conflict reload state (see EgressGroupMutateDialog). */
  conflict?: EgressConflictState
  onClose: () => void
  onDeleted: () => void
  /**
   * A 409 arrived: reload the directory and report the outcome. Resolves with
   * `idle` when the parent abandoned the reload (dialog closed / group
   * switched), so a stale outcome never reopens the conflict.
   */
  onConflict: () =>
    | Promise<EgressConflictState | void>
    | EgressConflictState
    | void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [pending, setPending] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [revision, setRevision] = useState(
    () => props.expectedRevision ?? props.group.revision
  )
  const sentRevision = useRef<number>(
    props.expectedRevision ?? props.group.revision
  )
  const [localConflict, setLocalConflict] = useState<EgressConflictState>({
    status: 'idle',
  })
  const groupId = props.group.id
  const dialogSeq = useRef(0)
  const allowedSeq = useRef(0)
  const seqRef = useRef(0)
  useEffect(() => {
    allowedSeq.current += 1
    dialogSeq.current = allowedSeq.current
    seqRef.current = 0
    setLocalConflict({ status: 'idle' })
    setRevision(props.expectedRevision ?? props.group.revision)
    sentRevision.current = props.expectedRevision ?? props.group.revision
    setAcceptedGroup(null)
    setError(null)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [groupId])

  const conflict = props.conflict ?? localConflict
  const latestGroup = (props.groups ?? []).find(
    (item) => item.id === props.group.id
  )
  // A same-revision 409 is a business rejection of this delete (binding
  // protection): the group is unchanged and the current revision stays usable
  // once the admin resolves the reason. A newer revision, a pending/failed
  // reload or a removed group still locks the old revision, and a confirmed
  // newer revision never falls back to the stale opened group's counts.
  const sameRevisionRejection =
    conflict.status === 'rejected' && conflict.revision === revision
  const staleRevision = conflict.status !== 'idle' && !sameRevisionRejection
  const readyGroup = conflict.status === 'ready' ? latestGroup : undefined
  const canConfirmLatest =
    readyGroup !== undefined && readyGroup.revision !== revision
  // Keep the refreshed counts after a confirmed revision is accepted: the
  // parent clears the conflict to `idle`, so the accepted group is remembered
  // here instead of reverting to the stale opened group.
  const [acceptedGroup, setAcceptedGroup] = useState<EgressGroup | null>(null)
  const current =
    readyGroup ??
    acceptedGroup ??
    (latestGroup && latestGroup.revision === revision ? latestGroup : null) ??
    props.group
  const bound = current.bound_channel_count > 0

  // Shared by the 409 follow-up and the failed-reload Retry button: only the
  // still-current dialog instance adopts the outcome, and only when the parent
  // does not drive `conflict` itself.
  const adoptConflict = async (
    instanceSeq: number,
    seq: number,
    applied: Promise<EgressConflictState | void> | EgressConflictState | void,
    propsConflict: boolean
  ) => {
    const outcome = await applied
    if (
      !session.isCurrent() ||
      dialogSeq.current !== instanceSeq ||
      seq !== seqRef.current ||
      propsConflict
    ) {
      return
    }
    setLocalConflict(
      outcome && outcome.status !== 'idle' ? outcome : { status: 'failed' }
    )
  }

  const remove = async () => {
    if (pending) return
    if (staleRevision) return
    setPending(true)
    setError(null)
    let ids: number[]
    try {
      ids = proofIds([props.group.id])
    } catch (caught: unknown) {
      setError(
        caught instanceof EgressIdError
          ? t('Egress ID exceeds the safe integer range')
          : getServerErrorMessage(caught, t('Operation failed'))
      )
      setPending(false)
      return
    }
    let authorized: Awaited<ReturnType<typeof session.authorize>> = null
    try {
      authorized = await session.authorize(
        EGRESS_PROOF_ACTIONS.deleteGroup,
        ids
      )
    } catch (caught: unknown) {
      setError(getServerErrorMessage(caught, t('Operation failed')))
      setPending(false)
      return
    }
    if (!authorized) {
      setPending(false)
      return
    }
    const request = authorized.request
    try {
      sentRevision.current = revision
      props.onRevisionSubmit?.(revision)
      await deleteEgressGroup(
        props.group.id,
        revision,
        authorized.proof,
        request.signal
      )
      if (!session.isCurrent()) return
      props.onDeleted()
    } catch (caught: unknown) {
      setError(getServerErrorMessage(caught, t('Failed to delete group')))
      const status = getServerErrorStatus(caught)
      if (status === 409) {
        const seq = ++seqRef.current
        const instanceSeq = dialogSeq.current
        const applied = props.onConflict()
        if (session.isCurrent() && seq === seqRef.current) {
          await adoptConflict(
            instanceSeq,
            seq,
            applied,
            props.conflict !== undefined
          )
        } else if (applied instanceof Promise) {
          // The dialog already closed or switched groups: the caller discards
          // the abandoned reload outcome; swallow it so it is not unhandled.
          void applied.catch(() => undefined)
        }
      }
    } finally {
      request.finish()
      setPending(false)
    }
  }

  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open && !pending) props.onClose()
      }}
      title={t('Delete group {{name}}?', { name: props.group.name })}
      desc={
        bound
          ? t(
              'This group is used by {{count}} channels. Remove those bindings before deleting it.',
              { count: current.bound_channel_count }
            )
          : t(
              'Deleting the group only removes the grouping. Nodes and their channel bindings by node stay unchanged.'
            )
      }
      destructive
      confirmText={t('Delete')}
      isLoading={pending}
      disabled={bound || staleRevision}
      handleConfirm={() => void remove()}
    >
      {conflict.status === 'refreshing' && (
        <p className='text-muted-foreground text-xs' role='status'>
          {t('Reloading the latest revision...')}
        </p>
      )}
      {conflict.status === 'failed' && (
        <div className='space-y-1 rounded-md border p-3 text-xs' role='status'>
          <p className='font-medium'>
            {t('This group was changed by another administrator.')}
          </p>
          <p className='text-muted-foreground'>
            {t('Failed to reload the latest revision')}
          </p>
          <button
            type='button'
            className='text-primary underline-offset-4 hover:underline'
            disabled={pending}
            onClick={() => {
              const seq = ++seqRef.current
              const instanceSeq = dialogSeq.current
              const applied = props.onConflict()
              if (!props.conflict) {
                void adoptConflict(
                  instanceSeq,
                  seq,
                  applied,
                  props.conflict !== undefined
                )
              }
            }}
          >
            {t('Retry')}
          </button>
        </div>
      )}
      {conflict.status === 'deleted' && (
        <p className='text-destructive text-xs' role='alert'>
          {t('This group no longer exists')}
        </p>
      )}
      {sameRevisionRejection && (
        <p className='text-muted-foreground text-xs' role='status'>
          {t(
            'This revision is still the latest. Resolve the reason above and delete again.'
          )}
        </p>
      )}
      {conflict.status === 'ready' && readyGroup && (
        <div className='space-y-1 rounded-md border p-3 text-xs' role='status'>
          <p className='font-medium'>
            {t('This group was changed by another administrator.')}
          </p>
          <p className='text-muted-foreground'>
            {t('{{eligible}} / {{total}} nodes available', {
              eligible: readyGroup.eligible_count,
              total: readyGroup.endpoint_ids.length,
            })}
            {' · '}
            {t('revision {{revision}}', { revision: readyGroup.revision })}
            {readyGroup.bound_channel_count > 0 && (
              <>
                {' · '}
                {t('{{count}} channels bound', {
                  count: readyGroup.bound_channel_count,
                })}
              </>
            )}
          </p>
          <button
            type='button'
            className='text-primary underline-offset-4 hover:underline'
            disabled={pending || !canConfirmLatest}
            onClick={() => {
              if (!canConfirmLatest || !readyGroup) return
              setRevision(readyGroup.revision)
              sentRevision.current = readyGroup.revision
              setAcceptedGroup(readyGroup)
              props.onExpectedRevisionChange?.(readyGroup.revision)
              setLocalConflict({ status: 'idle' })
              setError(null)
            }}
          >
            {t('Use the latest revision {{revision}} and retry', {
              revision: readyGroup.revision,
            })}
          </button>
        </div>
      )}
      {error && (
        <p role='alert' className='text-destructive text-sm'>
          {error}
        </p>
      )}
    </ConfirmDialog>
  )
}
