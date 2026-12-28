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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { synchronizeMihomo } from '../api'
import { useNodeRowActions } from '../hooks/use-node-row-actions'
import type { NodeBatch } from '../hooks/use-node-switches'
import { runInSession, useProxySession } from '../hooks/use-proxy-session'
import type { SubscriptionNodeRow } from '../lib/subscription-nodes'
import { TestSummary } from './proxy-test-controls'

/** What is going on with the nodes: changes and tests under way, their
 * outcome, and nodes the engine has not taken over yet or refused. */
export function SubscriptionNodeNotices(props: {
  nodes: readonly SubscriptionNodeRow[]
  onShowStatus: (status: SubscriptionNodeRow['status']) => void
}) {
  const { t } = useTranslation()
  const { switches, tests } = useNodeRowActions()
  const waiting = props.nodes.filter((node) => node.status === 'waiting').length
  const failed = props.nodes.filter((node) => node.status === 'failed').length
  return (
    <>
      {switches.batch && (
        <BatchNotice
          batch={switches.batch}
          onRetry={(batch) =>
            void switches.setMany(batch.remaining, batch.enabled)
          }
          onDismiss={switches.dismissBatch}
        />
      )}
      {tests.progress && (
        <Notice pending>
          {t('Testing {{done}} of {{total}}', { ...tests.progress })}
        </Notice>
      )}
      <TestSummary
        tests={tests}
        onShowFailures={() => props.onShowStatus('test_failed')}
      />
      {waiting > 0 && (
        <Notice pending>
          {t('{{count}} nodes are waiting for the engine', { count: waiting })}
        </Notice>
      )}
      {failed > 0 && (
        <FailedNotice
          count={failed}
          onShow={() => props.onShowStatus('failed')}
        />
      )}
    </>
  )
}

function Notice(props: {
  pending?: boolean
  alert?: boolean
  children: ReactNode
}) {
  return (
    <div
      role={props.alert ? 'alert' : 'status'}
      className='text-muted-foreground flex flex-wrap items-center gap-x-2 gap-y-1 text-xs'
    >
      {props.pending && <Spinner className='size-3.5' aria-hidden='true' />}
      {props.children}
    </div>
  )
}

function NoticeButton(props: {
  children: ReactNode
  disabled?: boolean
  onClick: () => void
}) {
  return (
    <Button
      size='sm'
      variant='link'
      className='h-auto p-0 text-xs'
      disabled={props.disabled}
      onClick={props.onClick}
    >
      {props.children}
    </Button>
  )
}

function BatchNotice(props: {
  batch: NodeBatch
  onRetry: (batch: NodeBatch) => void
  onDismiss: () => void
}) {
  const { t } = useTranslation()
  const batch = props.batch
  if (batch.running) {
    return (
      <Notice pending>
        {t('Updating {{done}} of {{total}}', {
          done: batch.done,
          total: batch.total,
        })}
      </Notice>
    )
  }
  const incomplete = batch.remaining.length > 0
  return (
    <div className='space-y-1'>
      <Notice alert={incomplete}>
        <span>
          {t('Completed {{done}} of {{total}}', {
            done: batch.done - batch.failures.length,
            total: batch.total,
          })}
        </span>
        {batch.error && <span className='text-destructive'>{batch.error}</span>}
        {incomplete && (
          <NoticeButton onClick={() => props.onRetry(batch)}>
            {t('Retry')}
          </NoticeButton>
        )}
        <NoticeButton onClick={props.onDismiss}>{t('Dismiss')}</NoticeButton>
      </Notice>
      {batch.failures.length > 0 && (
        <ul className='text-destructive max-h-28 space-y-0.5 overflow-y-auto text-xs'>
          {batch.failures.map(({ node, reason }) => (
            <li key={node.id} className='break-words'>
              {node.name}: {t(reason)}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

/** Nodes an instance refused. Their reason is in the row; this offers to hand
 * the configuration to every instance again. */
function FailedNotice(props: { count: number; onShow: () => void }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const session = useProxySession()
  const sync = useMutation({
    mutationFn: () => runInSession(session, undefined, synchronizeMihomo),
    meta: { errorToast: false },
    onSettled: () =>
      Promise.all(
        ['subscription-nodes', 'proxy-cluster'].map((key) =>
          client.invalidateQueries({ queryKey: [...session.queryKey, key] })
        )
      ),
  })
  return (
    <Notice alert>
      <span className='text-destructive'>
        {t('{{count}} nodes failed to synchronize', { count: props.count })}
      </span>
      <NoticeButton onClick={props.onShow}>{t('Show failures')}</NoticeButton>
      <NoticeButton disabled={sync.isPending} onClick={() => sync.mutate()}>
        {sync.isPending && <Spinner className='size-3' aria-hidden='true' />}
        {t('Retry')}
      </NoticeButton>
      {sync.isError && (
        <span className='text-destructive'>
          {getServerErrorMessage(sync.error, t('Failed to synchronize nodes'))}
        </span>
      )}
    </Notice>
  )
}
