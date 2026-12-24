import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { getMihomoSettings, setProxyNodeEnabled } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import type { ProxyNode } from '../types'

export function ProxyNodeEnableButton(props: { node: ProxyNode }) {
  const { t } = useTranslation()
  const session = useProxySession()
  const client = useQueryClient()
  const settings = useQuery({
    queryKey: [...session.queryKey, 'mihomo-settings'],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const result = await getMihomoSettings(request.signal)
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return result
      } finally {
        request.finish()
      }
    },
  })
  const [mutationError, setMutationError] = useState<string | null>(null)
  const mutation = useMutation({
    mutationFn: async () => {
      const authorized = await session.authorize('node_enable', [props.node.id])
      if (!authorized) return false
      try {
        if (!session.isCurrent()) return false
        await setProxyNodeEnabled(
          props.node.id,
          !props.node.enabled,
          authorized.proof,
          authorized.request.signal
        )
        return session.isCurrent()
      } finally {
        authorized.request.finish()
      }
    },
    onSuccess: (changed) => {
      if (changed && session.isCurrent()) {
        void client.invalidateQueries({ queryKey: session.queryKey })
      }
    },
    meta: { errorToast: false },
    onError: (failure) => {
      if (!session.isCurrent()) return
      // Unexpected server failures keep their neutral console message; the
      // shared error helper maps the old engine-disabled key to its neutral
      // translation.
      const message = getServerErrorMessage(failure, '')
      if (!message) return
      markServerErrorHandled(failure)
      setMutationError(message)
    },
  })
  const enabled =
    settings.isSuccess && settings.data.controller_url.trim() !== ''
  const canDisable = props.node.enabled
  const canEnable = enabled && props.node.supported
  if (!props.node.enabled && props.node.engine_status === 'failed') {
    return (
      <div className='space-y-1 text-end'>
        <Button
          size='sm'
          variant='outline'
          disabled={mutation.isPending || !props.node.supported}
          aria-label={t('Retry {{name}}', { name: props.node.name })}
          onClick={() => {
            setMutationError(null)
            mutation.mutate()
          }}
        >
          {t('Retry')}
        </Button>
        {mutation.isError && (
          <span role='alert' className='text-destructive block text-xs'>
            {mutationError || t('Failed to update node')}
          </span>
        )}
      </div>
    )
  }
  return (
    <div className='space-y-1 text-end'>
      <Button
        size='sm'
        variant='outline'
        disabled={mutation.isPending || (!canDisable && !canEnable)}
        aria-label={t(
          props.node.enabled ? 'Disable {{name}}' : 'Enable {{name}}',
          { name: props.node.name }
        )}
        onClick={() => {
          setMutationError(null)
          mutation.mutate()
        }}
      >
        {t(props.node.enabled ? 'Disable' : 'Enable')}
      </Button>
      {mutation.isError && (
        <span role='alert' className='text-destructive block text-xs'>
          {mutationError || t('Failed to update node')}
        </span>
      )}
    </div>
  )
}
