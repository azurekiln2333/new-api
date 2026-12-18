import { useQuery, useQueryClient } from '@tanstack/react-query'
import { CheckCircle2, Loader2, RefreshCw, XCircle } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Progress } from '@/components/ui/progress'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { handleServerError } from '@/lib/handle-server-error'
import { cn } from '@/lib/utils'

import {
  getNodeUpdateTargets,
  triggerNodeUpdate,
  getNodeUpdateStatus,
} from '../api'
import { nodeUpdateTargetReady } from '../node-update'
import type {
  NodeUpdateMode,
  NodeUpdateNodeStatus,
  NodeUpdateState,
  NodeUpdateStatusResponse,
} from '../types'

const NODE_UPDATE_POLL_INTERVAL_MS = 2_000

const NODE_STATUS_CLASS_NAME: Record<NodeUpdateNodeStatus, string> = {
  pending:
    'bg-amber-50 text-amber-700 dark:bg-amber-500/15 dark:text-amber-300',
  triggering: 'bg-sky-50 text-sky-700 dark:bg-sky-500/15 dark:text-sky-300',
  restarting: 'bg-sky-50 text-sky-700 dark:bg-sky-500/15 dark:text-sky-300',
  completed:
    'bg-emerald-50 text-emerald-700 dark:bg-emerald-500/15 dark:text-emerald-300',
  failed: 'bg-destructive/10 text-destructive dark:bg-destructive/20',
  skipped: 'bg-muted text-muted-foreground',
}

const NODE_STATUS_DOT_CLASS_NAME: Record<NodeUpdateNodeStatus, string> = {
  pending: 'bg-amber-500',
  triggering: 'bg-sky-500',
  restarting: 'bg-sky-500',
  completed: 'bg-emerald-500',
  failed: 'bg-destructive',
  skipped: 'bg-muted-foreground/50',
}

function decodeNodeUpdateState(
  value: NodeUpdateStatusResponse['data']
): NodeUpdateState | null {
  const state = value?.state
  if (!state || typeof state !== 'object') return null
  const candidate = state as NodeUpdateState
  if (!Array.isArray(candidate.nodes) || typeof candidate.mode !== 'string') {
    return null
  }
  return candidate
}

function taskFinished(value: NodeUpdateStatusResponse['data'] | undefined) {
  if (!value) return false
  return value.status === 'succeeded' || value.status === 'failed'
}

type NodeUpdateDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  onTriggered?: () => void
}

/**
 * Root-only manual multi-node update confirmation. The dialog only sends the
 * selected mode and node names; endpoints and tokens live in each node's
 * server environment and are never visible here.
 */
export function NodeUpdateDialog(props: NodeUpdateDialogProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [mode, setMode] = useState<NodeUpdateMode>('rolling')
  const [selected, setSelected] = useState<Record<string, boolean>>({})
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [taskActive, setTaskActive] = useState(false)
  const triggerAbort = useRef<AbortController | null>(null)

  const targetsQuery = useQuery({
    queryKey: ['system-info', 'node-update', 'targets'],
    queryFn: getNodeUpdateTargets,
    enabled: props.open,
    retry: false,
    staleTime: 5_000,
  })
  const targets = useMemo(
    () => targetsQuery.data?.data?.nodes ?? [],
    [targetsQuery.data]
  )
  const readyTargets = useMemo(
    () => targets.filter(nodeUpdateTargetReady),
    [targets]
  )
  const selfNode = targetsQuery.data?.data?.self ?? ''

  useEffect(() => {
    if (!props.open) return
    setSelected((current) => {
      const next: Record<string, boolean> = {}
      let changed = false
      for (const target of readyTargets) {
        const value = current[target.node_name] ?? true
        next[target.node_name] = value
        if (current[target.node_name] !== value) changed = true
      }
      if (Object.keys(current).length !== Object.keys(next).length) {
        changed = true
      }
      return changed ? next : current
    })
  }, [props.open, readyTargets])

  const statusQuery = useQuery({
    queryKey: ['system-info', 'node-update', 'status'],
    queryFn: ({ signal }) => getNodeUpdateStatus(signal),
    enabled: props.open,
    retry: false,
    refetchInterval: (query) =>
      props.open && taskActive && !taskFinished(query.state.data?.data)
        ? NODE_UPDATE_POLL_INTERVAL_MS
        : false,
    refetchIntervalInBackground: false,
  })
  const activeTask = statusQuery.data?.data ?? null
  const state = decodeNodeUpdateState(activeTask)
  const running =
    activeTask !== null &&
    (activeTask.status === 'pending' || activeTask.status === 'running')

  useEffect(() => {
    setTaskActive(running)
  }, [running])

  // Stop polling and abort in-flight requests whenever the dialog closes or
  // unmounts.
  const cancelVerification = verification.cancel
  useEffect(() => {
    if (props.open) return
    setTaskActive(false)
    triggerAbort.current?.abort()
    triggerAbort.current = null
    cancelVerification()
  }, [props.open, cancelVerification])

  useEffect(() => {
    return () => {
      triggerAbort.current?.abort()
    }
  }, [])

  const selectedNodes = useMemo(
    () =>
      readyTargets
        .filter((target) => selected[target.node_name] !== false)
        .map((target) => target.node_name)
        .sort(),
    [readyTargets, selected]
  )

  const close = () => {
    props.onOpenChange(false)
  }

  const submit = async () => {
    if (isSubmitting || selectedNodes.length === 0 || running) return
    setIsSubmitting(true)
    const bodyText = JSON.stringify({ mode, nodes: selectedNodes })
    const controller = new AbortController()
    triggerAbort.current = controller
    try {
      const proof = await verification.requestVerification({
        scope: 'instance_update.trigger',
        context: { mode, nodes: selectedNodes },
        title: t('Verify node update'),
        description: t(
          'Confirm your identity before restarting the selected nodes.'
        ),
      })
      if (!proof) return
      const task = await triggerNodeUpdate(
        bodyText,
        proof.proof_token,
        controller.signal
      )
      setTaskActive(true)
      if (task) {
        queryClient.setQueryData<NodeUpdateStatusResponse>(
          ['system-info', 'node-update', 'status'],
          (previous) => ({
            success: true,
            message: previous?.message ?? '',
            data: task,
          })
        )
      }
      toast.success(t('Node update started'))
      props.onTriggered?.()
      void statusQuery.refetch()
      void queryClient.invalidateQueries({
        queryKey: ['system-info', 'system-tasks'],
      })
    } catch (error) {
      handleServerError(error, t('Operation failed'))
    } finally {
      setIsSubmitting(false)
      if (triggerAbort.current === controller) {
        triggerAbort.current = null
      }
    }
  }

  const toggleAll = (checked: boolean) => {
    const next: Record<string, boolean> = {}
    for (const target of readyTargets) {
      next[target.node_name] = checked
    }
    setSelected(next)
  }

  const allSelected =
    readyTargets.length > 0 &&
    readyTargets.every((target) => selected[target.node_name] !== false)

  const progress = state ? Math.max(0, Math.min(100, state.progress ?? 0)) : 0
  const taskFailed =
    activeTask?.status === 'failed' ||
    state?.nodes.some((node) => node.status === 'failed') === true

  return (
    <>
      <Dialog
        open={props.open}
        onOpenChange={props.onOpenChange}
        title={
          <span className='inline-flex items-center gap-2'>
            <RefreshCw className='size-4' aria-hidden='true' />
            {t('Update nodes')}
          </span>
        }
        description={t(
          'Restart selected nodes through each host manual updater. Rolling updates one node at a time and updates this node last.'
        )}
        contentClassName='sm:max-w-xl'
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              onClick={close}
              disabled={isSubmitting}
            >
              {t('Close')}
            </Button>
            <Button
              type='button'
              onClick={() => void submit()}
              disabled={isSubmitting || running || selectedNodes.length === 0}
            >
              {isSubmitting && (
                <Loader2
                  data-icon='inline-start'
                  className='size-3.5 animate-spin'
                  aria-hidden='true'
                />
              )}
              {isSubmitting
                ? t('Starting...')
                : t('Update {{count}} nodes', { count: selectedNodes.length })}
            </Button>
          </>
        }
      >
        <div className='space-y-4'>
          <fieldset className='space-y-2'>
            <legend className='text-sm font-medium'>{t('Update mode')}</legend>
            <RadioGroup
              value={mode}
              onValueChange={(value) => {
                if (value === 'rolling' || value === 'parallel') setMode(value)
              }}
              aria-label={t('Update mode')}
            >
              <label className='flex cursor-pointer items-start gap-2 rounded-md border p-2.5'>
                <RadioGroupItem value='rolling' className='mt-0.5' />
                <span className='min-w-0'>
                  <span className='block text-sm font-medium'>
                    {t('Rolling (one by one, recommended)')}
                  </span>
                  <span className='text-muted-foreground block text-xs'>
                    {t(
                      'Waits for each node to restart and report back before continuing. This node updates last.'
                    )}
                  </span>
                </span>
              </label>
              <label className='flex cursor-pointer items-start gap-2 rounded-md border p-2.5'>
                <RadioGroupItem value='parallel' className='mt-0.5' />
                <span className='min-w-0'>
                  <span className='block text-sm font-medium'>
                    {t('All at once (parallel)')}
                  </span>
                  <span className='text-muted-foreground block text-xs'>
                    {t(
                      'Sends update requests to every selected node at the same time.'
                    )}
                  </span>
                </span>
              </label>
            </RadioGroup>
          </fieldset>

          <div className='space-y-2'>
            <div className='flex items-center justify-between gap-2'>
              <span className='text-sm font-medium'>{t('Target nodes')}</span>
              {readyTargets.length > 0 && (
                <Button
                  type='button'
                  variant='ghost'
                  size='sm'
                  onClick={() => toggleAll(!allSelected)}
                  disabled={running}
                >
                  {allSelected ? t('Clear selection') : t('Select all')}
                </Button>
              )}
            </div>
            {(() => {
              if (targetsQuery.isPending) {
                return (
                  <div className='text-muted-foreground flex items-center gap-2 py-3 text-sm'>
                    <Loader2
                      className='size-4 animate-spin'
                      aria-hidden='true'
                    />
                    {t('Loading...')}
                  </div>
                )
              }
              if (targetsQuery.isError) {
                return (
                  <div className='text-destructive text-sm' role='alert'>
                    {t('We could not load instances.')}
                  </div>
                )
              }
              if (readyTargets.length === 0) {
                return (
                  <div className='text-muted-foreground rounded-md border border-dashed px-3 py-4 text-center text-sm'>
                    {t(
                      'No online node has a manual updater configured. Set NODE_UPDATE_WEBHOOK_URL and NODE_UPDATE_WEBHOOK_TOKEN on the node and restart it.'
                    )}
                  </div>
                )
              }
              return (
                <ul className='space-y-1.5'>
                  {targets.map((target) => {
                    const ready = nodeUpdateTargetReady(target)
                    let reason = ''
                    if (!target.online) reason = t('Offline')
                    else if (!target.update_capable) {
                      reason = t('Updater not configured')
                    }
                    const inputId = `node-update-target-${target.node_name}`
                    return (
                      <li
                        key={target.node_name}
                        className='flex items-center gap-2 rounded-md border px-3 py-2'
                      >
                        <Checkbox
                          id={inputId}
                          checked={
                            ready && selected[target.node_name] !== false
                          }
                          disabled={!ready || running}
                          onCheckedChange={(checked) =>
                            setSelected((current) => ({
                              ...current,
                              [target.node_name]: checked === true,
                            }))
                          }
                        />
                        <label
                          htmlFor={inputId}
                          className={cn(
                            'flex min-w-0 flex-1 items-center gap-2 text-sm',
                            !ready && 'text-muted-foreground'
                          )}
                        >
                          <span className='truncate font-medium'>
                            {target.node_name}
                          </span>
                          {target.node_name === selfNode && (
                            <Badge variant='outline' className='shrink-0'>
                              {t('This node')}
                            </Badge>
                          )}
                          {!ready && reason && (
                            <span className='text-muted-foreground shrink-0 text-xs'>
                              {reason}
                            </span>
                          )}
                        </label>
                      </li>
                    )
                  })}
                </ul>
              )
            })()}
          </div>

          {activeTask && (
            <div className='space-y-2 rounded-md border p-3'>
              <div className='flex items-center justify-between gap-2'>
                <span className='text-sm font-medium'>{t('Progress')}</span>
                <Badge
                  variant='secondary'
                  className={cn(
                    taskFailed
                      ? 'bg-destructive/10 text-destructive dark:bg-destructive/20'
                      : 'bg-sky-50 text-sky-700 dark:bg-sky-500/15 dark:text-sky-300'
                  )}
                >
                  {(() => {
                    if (activeTask.status === 'succeeded') return t('Completed')
                    if (activeTask.status === 'failed') return t('Failed')
                    if (running && state?.current) {
                      return t('Updating {{name}}', { name: state.current })
                    }
                    return t('Running')
                  })()}
                </Badge>
              </div>
              <Progress value={progress} aria-label={t('Progress')} />
              {state && state.nodes.length > 0 && (
                <ul className='space-y-1.5'>
                  {state.nodes.map((node) => {
                    const statusText: Record<NodeUpdateNodeStatus, string> = {
                      pending: t('Pending'),
                      triggering: t('Triggering update'),
                      restarting: t('Restarting'),
                      completed: t('Completed'),
                      failed: t('Failed'),
                      skipped: t('Skipped'),
                    }
                    return (
                      <li
                        key={node.node_name}
                        className='flex items-center justify-between gap-2 text-xs'
                      >
                        <span className='flex min-w-0 items-center gap-1.5'>
                          {node.status === 'completed' && (
                            <CheckCircle2
                              className='size-3.5 text-emerald-600'
                              aria-hidden='true'
                            />
                          )}
                          {node.status === 'failed' && (
                            <XCircle
                              className='text-destructive size-3.5'
                              aria-hidden='true'
                            />
                          )}
                          {(node.status === 'triggering' ||
                            node.status === 'restarting') && (
                            <Loader2
                              className='size-3.5 animate-spin'
                              aria-hidden='true'
                            />
                          )}
                          <span className='truncate font-medium'>
                            {node.node_name}
                          </span>
                        </span>
                        <Badge
                          variant='secondary'
                          className={cn(
                            'gap-1.5 shrink-0',
                            NODE_STATUS_CLASS_NAME[node.status]
                          )}
                        >
                          <span
                            className={cn(
                              'size-1.5 rounded-full',
                              NODE_STATUS_DOT_CLASS_NAME[node.status]
                            )}
                            aria-hidden='true'
                          />
                          {statusText[node.status]}
                        </Badge>
                      </li>
                    )
                  })}
                </ul>
              )}
              {activeTask.error && (
                <p className='text-destructive text-xs' role='alert'>
                  {activeTask.error}
                </p>
              )}
            </div>
          )}
        </div>
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
