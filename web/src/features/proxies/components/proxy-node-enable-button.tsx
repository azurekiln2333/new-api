import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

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
  })
  const enabled =
    settings.isSuccess && settings.data.controller_url.trim() !== ''
  const canDisable = props.node.enabled
  const canEnable = enabled && props.node.supported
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
        onClick={() => mutation.mutate()}
      >
        {t(props.node.enabled ? 'Disable' : 'Enable')}
      </Button>
      {mutation.isError && (
        <p role='alert' className='text-destructive text-xs'>
          {t('Failed to update node')}
        </p>
      )}
    </div>
  )
}
