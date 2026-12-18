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
import type { TFunction } from 'i18next'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import {
  getServerErrorMessage,
  getServerErrorStatus,
} from '@/lib/server-error-message'

import {
  type EgressEndpoint,
  type EgressGroup,
  EGRESS_PROOF_ACTIONS,
  EgressIdError,
  createEgressGroup,
  proofIds,
  updateEgressGroup,
} from '../egress-api'
import { useProxySession } from '../hooks/use-proxy-session'
import {
  EgressCatalogMultiSelect,
  egressRefsToOptions,
  egressUnavailableReasonLabel,
  type EgressCatalogOption,
} from './egress-catalog-select'

export type EgressConflictState = {
  status: 'idle' | 'refreshing' | 'ready' | 'failed' | 'deleted' | 'rejected'
  /** Sequence of the conflict this state belongs to (0 = none). */
  seq?: number
  /** Current group revision when the reload found the same revision: the
   * 409 was a business rejection (binding protection, duplicate name) rather
   * than a version conflict, so the corrected draft may be saved again without
   * discarding it or bumping the revision. */
  revision?: number
}

export interface EgressGroupMutateDialogProps {
  group?: EgressGroup
  endpoints: EgressEndpoint[]
  /** Freshly loaded groups (after a conflict reload); used to show the
   * latest revision and bound count without discarding the draft. */
  groups?: EgressGroup[]
  /** True only when the directory loaded completely. */
  directoryLoaded?: boolean
  /** Revision to send as expected_revision; defaults to group.revision. */
  expectedRevision?: number
  /**
   * Conflict reload state driven by the parent. The latest revision is only
   * offered once the refresh succeeded and still found this group; while
   * refreshing, after a failed refresh or after the group disappeared the
   * dialog keeps the draft and blocks retrying with the old revision.
   */
  conflict?: EgressConflictState
  onClose: () => void
  onSaved: (group?: EgressGroup) => void
  /**
   * A 409/404 arrived after the draft was submitted: reload the directory and
   * report the failure. The dialog keeps the draft open so the admin can
   * review the refreshed state and explicitly retry with the new revision.
   * The returned promise resolves with the followed-up state (`idle` when the
   * parent abandoned the reload, e.g. after the dialog closed or switched to
   * another group), so a stale reload outcome never reopens the conflict.
   */
  onConflict: () =>
    | Promise<EgressConflictState | void>
    | EgressConflictState
    | void
  /** Raised when the admin accepts the latest revision for a retry. */
  onExpectedRevisionChange?: (revision: number) => void
  /** Raised with the revision each submit sends, so the parent can tell a
   * same-revision business rejection from a newer-revision conflict. */
  onRevisionSubmit?: (revision: number) => void
}

function refLabel(id: string): string {
  return `member:${id}`
}

function groupDirectoryOptions(
  endpoints: readonly EgressEndpoint[],
  t: TFunction
): EgressCatalogOption[] {
  const options: EgressCatalogOption[] = []
  for (const endpoint of endpoints) {
    if (endpoint.kind !== 'cluster_node') continue
    const reason = endpoint.eligible
      ? t('Online')
      : egressUnavailableReasonLabel(
          endpoint.unavailable_reason || 'unknown',
          t
        )
    const hint = [reason, endpoint.region].filter(Boolean).join(' · ')
    options.push({
      value: refLabel(endpoint.id),
      label: endpoint.name || endpoint.source_key,
      hint: hint || t('Egress option'),
    })
  }
  return options
}

/** Create or edit one region group (POST / PUT /groups). */
export function EgressGroupMutateDialog(props: EgressGroupMutateDialogProps) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [name, setName] = useState(props.group?.name ?? '')
  const [description, setDescription] = useState(props.group?.description ?? '')
  const [enabled, setEnabled] = useState(props.group?.enabled ?? true)
  const [selectedRefs, setSelectedRefs] = useState<string[]>(
    (props.group?.endpoint_ids ?? []).map(refLabel)
  )
  const [error, setError] = useState<string | null>(null)
  const [pending, setPending] = useState(false)
  // The revision the form was opened with. A successful save closes the
  // dialog, so every retry after a conflict must use the freshly loaded
  // revision instead of the stale one captured in props.group.
  const [revision, setRevision] = useState(
    () => props.expectedRevision ?? props.group?.revision
  )
  // Tracked locally so the parent learns which revision each submit used:
  // a 409 reload that still shows this revision is a business rejection.
  const sentRevision = useRef<number | undefined>(
    props.expectedRevision ?? props.group?.revision
  )
  // Local conflict state used only when a parent does not supply `conflict`
  // (isolated dialog usage). When the parent does supply it, the parent is the
  // single source of truth for the reload outcome.
  const [localConflict, setLocalConflict] = useState<EgressConflictState>({
    status: 'idle',
  })
  // Sequence of the currently open dialog instance: responses belonging to a
  // previous group or a closed dialog are discarded.
  const groupId = props.group?.id
  const dialogSeq = useRef(0)
  const allowedSeq = useRef(0)
  const seqRef = useRef(0)
  useEffect(() => {
    allowedSeq.current += 1
    dialogSeq.current = allowedSeq.current
    seqRef.current = 0
    setLocalConflict({ status: 'idle' })
    setRevision(props.expectedRevision ?? props.group?.revision)
    sentRevision.current = props.expectedRevision ?? props.group?.revision
    setError(null)
    setName(props.group?.name ?? '')
    setDescription(props.group?.description ?? '')
    setEnabled(props.group?.enabled ?? true)
    setSelectedRefs((props.group?.endpoint_ids ?? []).map(refLabel))
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [groupId])

  const conflict = props.conflict ?? localConflict
  const latestGroup = props.group
    ? (props.groups ?? []).find((item) => item.id === props.group?.id)
    : undefined
  // A same-revision 409 (binding protection, duplicate name) keeps the draft
  // editable: the admin corrects the input and saves again. A newer revision,
  // a pending/failed reload or a removed group still locks the old revision
  // until the admin explicitly confirms the refreshed one.
  const sameRevisionRejection =
    props.group !== undefined &&
    conflict.status === 'rejected' &&
    conflict.revision === revision
  const staleRevision =
    props.group !== undefined &&
    conflict.status !== 'idle' &&
    !sameRevisionRejection
  const canConfirmLatest =
    conflict.status === 'ready' &&
    latestGroup !== undefined &&
    latestGroup.revision !== revision

  const directoryOptions = useMemo(
    () => groupDirectoryOptions(props.endpoints, t),
    [props.endpoints, t]
  )
  const options = useMemo(
    () =>
      egressRefsToOptions(
        selectedRefs,
        directoryOptions,
        t,
        props.directoryLoaded ?? true
      ),
    [directoryOptions, selectedRefs, t, props.directoryLoaded]
  )

  const save = async () => {
    if (pending) return
    if (staleRevision) return
    const trimmedName = name.trim()
    if (!trimmedName) {
      setError(t('Name is required'))
      return
    }
    setPending(true)
    setError(null)
    const isEdit = props.group !== undefined
    const action = isEdit
      ? EGRESS_PROOF_ACTIONS.updateGroup
      : EGRESS_PROOF_ACTIONS.createGroup
    let ids: number[]
    try {
      ids = proofIds(isEdit && props.group ? [props.group.id] : [])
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
      authorized = await session.authorize(action, ids)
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
    let created: EgressGroup | undefined
    try {
      const endpointIds = selectedRefs
        .filter((ref) => ref.startsWith('member:'))
        .map((ref) => ref.slice('member:'.length))
      if (isEdit && props.group) {
        if (revision === undefined) {
          throw new Error('Missing egress group revision')
        }
        sentRevision.current = revision
        props.onRevisionSubmit?.(revision)
        const updated = await updateEgressGroup(
          props.group.id,
          revision,
          {
            name: trimmedName,
            description: description.trim(),
            enabled,
            endpoint_ids: endpointIds,
          },
          authorized.proof,
          request.signal
        )
        setRevision(updated.revision)
      } else {
        created = await createEgressGroup(
          {
            name: trimmedName,
            description: description.trim(),
            enabled,
            endpoint_ids: endpointIds,
          },
          authorized.proof,
          request.signal
        )
      }
      if (!session.isCurrent()) return
      props.onSaved(created)
    } catch (caught: unknown) {
      setError(getServerErrorMessage(caught, t('Operation failed')))
      const status = getServerErrorStatus(caught)
      if (status === 409) {
        const seq = ++seqRef.current
        const instanceSeq = dialogSeq.current
        // Avoid unhandled rejections if the dialog closed before this point.
        const applied = Promise.resolve(props.onConflict())
        if (!session.isCurrent()) {
          void applied.catch(() => undefined)
          return
        }
        const outcome = await applied
        // Only the still-current dialog instance may adopt the parent's
        // outcome; a reload that finished after close or a group switch is
        // dropped (the parent answers `idle` in that case).
        if (
          !session.isCurrent() ||
          dialogSeq.current !== instanceSeq ||
          seq !== seqRef.current
        ) {
          return
        }
        if (!props.conflict) {
          setLocalConflict(
            outcome && outcome.status !== 'idle'
              ? outcome
              : { status: 'failed', seq }
          )
        }
      }
    } finally {
      request.finish()
      setPending(false)
    }
  }

  const conflictVisible =
    conflict.status !== 'idle' && conflict.status !== 'rejected'
  const readyGroup = conflict.status === 'ready' ? latestGroup : undefined

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) props.onClose()
      }}
      title={props.group ? t('Edit region group') : t('Create region group')}
      description={t(
        'Group cluster nodes by region. Channels can require or exclude these groups.'
      )}
      footer={
        <div className='flex flex-wrap justify-end gap-2'>
          <Button variant='outline' onClick={props.onClose}>
            {t('Cancel')}
          </Button>
          <Button
            disabled={pending || staleRevision}
            onClick={() => void save()}
          >
            {pending ? t('Saving...') : t('Save')}
          </Button>
        </div>
      }
    >
      <div className='flex flex-col gap-4'>
        <div className='space-y-1.5'>
          <Label htmlFor='egress-group-name'>{t('Name')}</Label>
          <Input
            id='egress-group-name'
            value={name}
            maxLength={100}
            onChange={(event) => setName(event.target.value)}
          />
        </div>
        <div className='space-y-1.5'>
          <Label htmlFor='egress-group-description'>{t('Description')}</Label>
          <Textarea
            id='egress-group-description'
            rows={2}
            value={description}
            onChange={(event) => setDescription(event.target.value)}
          />
        </div>
        <div className='flex items-center gap-2'>
          <Switch
            id='egress-group-enabled'
            checked={enabled}
            onCheckedChange={setEnabled}
          />
          <Label htmlFor='egress-group-enabled'>{t('Enabled')}</Label>
        </div>
        <div className='space-y-1.5'>
          <Label>{t('Cluster nodes')}</Label>
          <EgressCatalogMultiSelect
            id='egress-group-endpoints'
            ariaLabel={t('Select cluster nodes')}
            options={options}
            selected={selectedRefs}
            onChange={setSelectedRefs}
            placeholder={t('Select cluster nodes')}
            emptyText={t('No cluster nodes available')}
            complete={props.directoryLoaded ?? true}
          />
          <p className='text-muted-foreground text-xs'>
            {t('Offline nodes stay in the group and keep their selection.')}
          </p>
        </div>
        {conflictVisible && conflict.status === 'refreshing' && (
          <p className='text-muted-foreground text-xs' role='status'>
            {t('Reloading the latest revision...')}
          </p>
        )}
        {conflict.status === 'failed' && (
          <div
            className='space-y-1 rounded-md border p-3 text-xs'
            role='status'
          >
            <p className='font-medium'>
              {t('This group was changed by another administrator.')}
            </p>
            <p className='text-muted-foreground'>
              {t('Failed to reload the latest revision')}
            </p>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={pending}
              onClick={() => {
                const seq = ++seqRef.current
                const instanceSeq = dialogSeq.current
                const applied = props.onConflict()
                const promise = Promise.resolve(applied)
                if (!props.conflict) {
                  void promise.then((outcome) => {
                    if (
                      dialogSeq.current !== instanceSeq ||
                      seq !== seqRef.current
                    ) {
                      return
                    }
                    setLocalConflict(
                      outcome && outcome.status !== 'idle'
                        ? outcome
                        : { status: 'failed', seq }
                    )
                  })
                } else {
                  void promise.catch(() => undefined)
                }
              }}
            >
              {t('Retry')}
            </Button>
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
              'This revision is still the latest. Correct the input and save again.'
            )}
          </p>
        )}
        {conflict.status === 'ready' && readyGroup && (
          <div
            className='space-y-1 rounded-md border p-3 text-xs'
            role='status'
          >
            <p className='font-medium'>
              {t('This group was changed by another administrator.')}
            </p>
            <p className='text-muted-foreground'>
              {t('{{eligible}} / {{total}} nodes available', {
                eligible: readyGroup.eligible_count,
                total: readyGroup.endpoint_ids.length,
              })}
              {' · '}
              {t('revision {{revision}}', {
                revision: readyGroup.revision,
              })}
              {readyGroup.bound_channel_count > 0 && (
                <>
                  {' · '}
                  {t('{{count}} channels bound', {
                    count: readyGroup.bound_channel_count,
                  })}
                </>
              )}
            </p>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={!canConfirmLatest || pending}
              onClick={() => {
                if (!canConfirmLatest || !readyGroup) return
                setRevision(readyGroup.revision)
                sentRevision.current = readyGroup.revision
                props.onExpectedRevisionChange?.(readyGroup.revision)
                setLocalConflict({ status: 'idle' })
                setError(null)
              }}
            >
              {t('Use the latest revision {{revision}} and retry', {
                revision: readyGroup.revision,
              })}
            </Button>
          </div>
        )}
        {error && (
          <p role='alert' className='text-destructive text-sm'>
            {error}
          </p>
        )}
      </div>
    </Dialog>
  )
}
