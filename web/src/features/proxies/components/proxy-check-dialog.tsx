import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { markServerErrorHandled } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  checkProxyQuality,
  testProxy,
  type ProxyQualityResult,
  type ProxyTestResult,
} from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import { proxyDisplayTitle, proxyEndpointLabel } from '../lib/proxy-display'
import type { ProxyView } from '../types'

type ProxyCheckKind = 'test' | 'quality'

function qualityStatus(status: string) {
  if (status === 'pass') return 'Passed'
  if (status === 'challenge') return 'Challenge'
  return 'Failed'
}

export function ProxyCheckDialog(props: {
  proxy: ProxyView | null
  kind: ProxyCheckKind | null
  onClose: () => void
}) {
  const { t } = useTranslation()
  const session = useProxySession()
  const [running, setRunning] = useState(false)
  const [error, setError] = useState('')
  const [testResult, setTestResult] = useState<ProxyTestResult | null>(null)
  const [qualityResult, setQualityResult] = useState<ProxyQualityResult | null>(
    null
  )

  if (!props.proxy || !props.kind) return null
  const proxy = props.proxy
  const kind = props.kind
  const title = kind === 'test' ? t('Test proxy') : t('Proxy quality')

  const run = async () => {
    if (running) return
    setRunning(true)
    setError('')
    setTestResult(null)
    setQualityResult(null)
    const authorized = await session.authorize(kind, [proxy.id])
    if (!authorized) {
      setRunning(false)
      return
    }
    try {
      if (!session.isCurrent()) return
      if (kind === 'test') {
        setTestResult(
          await testProxy(proxy.id, authorized.proof, authorized.request.signal)
        )
      } else {
        setQualityResult(
          await checkProxyQuality(
            proxy.id,
            authorized.proof,
            authorized.request.signal
          )
        )
      }
    } catch (failure) {
      if (session.isCurrent()) {
        markServerErrorHandled(failure)
        setError(getServerErrorMessage(failure, t('Failed to check proxy')))
      }
    } finally {
      authorized.request.finish()
      if (session.isCurrent()) setRunning(false)
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !running) props.onClose()
      }}
      title={title}
      contentClassName='sm:max-w-lg'
      footer={
        <Button
          type='button'
          variant='outline'
          disabled={running}
          onClick={props.onClose}
        >
          {t('Close')}
        </Button>
      }
    >
      <div className='space-y-4'>
        <p className='text-muted-foreground text-sm break-all'>
          {proxyDisplayTitle(proxy)} · {proxyEndpointLabel(proxy)}
        </p>
        {error && (
          <p role='alert' className='text-destructive text-sm'>
            {error}
          </p>
        )}
        {testResult && (
          <dl className='grid gap-3 sm:grid-cols-2'>
            <div>
              <dt className='text-muted-foreground text-xs'>
                {t('Connection status')}
              </dt>
              <dd>{testResult.success ? t('Passed') : t('Failed')}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground text-xs'>{t('Latency')}</dt>
              <dd>{testResult.latency_ms} ms</dd>
            </div>
            <div>
              <dt className='text-muted-foreground text-xs'>{t('Exit IP')}</dt>
              <dd className='font-mono'>{testResult.exit_ip || '—'}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground text-xs'>{t('Country')}</dt>
              <dd>{testResult.country || '—'}</dd>
            </div>
          </dl>
        )}
        {qualityResult && (
          <dl className='grid gap-3 sm:grid-cols-2'>
            <div>
              <dt className='text-muted-foreground text-xs'>{t('Grade')}</dt>
              <dd>{qualityResult.grade}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground text-xs'>{t('Score')}</dt>
              <dd>{qualityResult.score}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground text-xs'>{t('Passed')}</dt>
              <dd>{qualityResult.passed_count}</dd>
            </div>
            <div>
              <dt className='text-muted-foreground text-xs'>{t('Failed')}</dt>
              <dd>{qualityResult.failed_count}</dd>
            </div>
            <div className='sm:col-span-2'>
              <dt className='text-muted-foreground text-xs'>
                {t('Quality targets')}
              </dt>
              <dd className='mt-1 space-y-1'>
                {qualityResult.items.map((item) => (
                  <div
                    key={item.target}
                    className='flex justify-between gap-2 text-sm'
                  >
                    <span>{item.target}</span>
                    <span>{t(qualityStatus(item.status))}</span>
                  </div>
                ))}
              </dd>
            </div>
          </dl>
        )}
        <Button type='button' disabled={running} onClick={() => void run()}>
          {t(running ? 'Checking...' : 'Run check')}
        </Button>
      </div>
    </Dialog>
  )
}
