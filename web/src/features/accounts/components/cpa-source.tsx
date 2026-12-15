import { useQueryClient } from '@tanstack/react-query'
import { AlertCircle, RefreshCw, Settings2 } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'

import { testCpaConnection, updateCpaSettings } from '../cpa-api'
import type { CpaSettingsInput } from '../cpa-types'
import { useCpaImport } from '../hooks/use-cpa-import'
import { useCpaSource } from '../hooks/use-cpa-source'
import { cpaUsageQueryKey, fetchCpaUsage } from '../hooks/use-cpa-usage'
import { CpaCredentialsTable } from './cpa-credentials-table'
import { CpaImportDialog } from './cpa-import-dialog'
import { useAccounts } from './accounts-provider'
import { CpaSettingsDialog, type CpaActionOwner } from './cpa-settings-dialog'

export function CpaSource(props: { sourceControl?: ReactNode }) {
  const source = useCpaSource()
  return <CpaSourceContent key={JSON.stringify([...source.scope.queryKey, source.revision])} source={source} sourceControl={props.sourceControl} />
}

function CpaSourceContent(props: { source: ReturnType<typeof useCpaSource>; sourceControl?: ReactNode }) {
  const { t } = useTranslation()
  const accounts = useAccounts()
  const source = props.source
  const queryClient = useQueryClient()
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [testing, setTesting] = useState(false)
  const [saving, setSaving] = useState(false)
  const [refreshingAll, setRefreshingAll] = useState(false)
  const [actionError, setActionError] = useState('')
  const [selectionEpoch, setSelectionEpoch] = useState(0)
  const cpaImport = useCpaImport({
    revision: source.revision,
    scope: source.scope,
    stopped: source.stopped || testing || saving || refreshingAll || settingsOpen || source.list.isFetching,
    onFailure: source.captureFailure,
    requiresSettingsReload: source.importReloadRequired,
    onSettingsChanged: () => { source.setImportReloadRequired(true); setSelectionEpoch((epoch) => epoch + 1) },
  })
  const actionPending = useRef(false)
  const batchRequest = useRef<CpaActionOwner | null>(null)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false; batchRequest.current?.abort() }
  }, [])

  const handleFailure = (error: unknown) => {
    const failure = source.captureFailure(error)
    setActionError(failure.message)
    return failure
  }

  const saveSettings = async (input: CpaSettingsInput, proof: string, owner: CpaActionOwner) => {
    if (actionPending.current || !owner.isCurrent()) return
    batchRequest.current?.abort()
    actionPending.current = true
    setSaving(true)
    setActionError('')
    try {
      const saved = await updateCpaSettings(input, proof, owner.signal)
      if (!owner.isCurrent()) return
      source.updateSettings(saved, input)
      setSettingsOpen(false)
    } catch (error) {
      if (owner.isCurrent()) throw handleFailure(error)
    } finally {
      actionPending.current = false
      if (mounted.current) setSaving(false)
    }
  }

  const probe = async (proof: string, owner: CpaActionOwner) => {
    if (actionPending.current || !owner.isCurrent() || !source.revision) return
    actionPending.current = true
    batchRequest.current?.abort()
    setTesting(true)
    setActionError('')
    try {
      const result = await testCpaConnection(source.revision, proof, owner.signal)
      if (!owner.isCurrent()) return
      await source.applyProbe(result, owner)
      if (owner.isCurrent()) setSelectionEpoch((epoch) => epoch + 1)
    } catch (error) {
      if (owner.isCurrent()) throw handleFailure(error)
    } finally {
      actionPending.current = false
      if (mounted.current) setTesting(false)
    }
  }

  const probeFromHeader = async () => {
    if (actionPending.current) return
    const owner = source.scope.begin()
    try {
      const proof = await accounts.authorizeOperation({
        scope: 'cpa.connection.test', context: { revision: source.revision },
      }, undefined, owner.signal)
      if (proof && owner.isCurrent()) await probe(proof, owner)
    } catch (error) {
      if (owner.isCurrent()) handleFailure(error)
    } finally { owner.finish() }
  }

  const items = source.list.data?.items ?? []
  const supported = items.filter((credential) => ['claude', 'codex'].includes(credential.provider.toLowerCase()))
  const refreshAllUsage = async () => {
    if (batchRequest.current || source.stopped) return
    const owner = source.scope.begin()
    if (!owner.isCurrent()) { owner.abort(); owner.finish(); return }
    batchRequest.current = owner
    const queryKey = source.queryKey
    const revision = source.revision
    setRefreshingAll(true)
    const authIndexes = supported.map((credential) => credential.auth_index)
    try {
      for (let offset = 0; offset < authIndexes.length; offset += 2) {
        if (!owner.isCurrent() || source.getGate()) break
        await Promise.allSettled(authIndexes.slice(offset, offset + 2).map(async (authIndex) => {
          if (!owner.isCurrent() || source.getGate()) return
          const usage = await fetchCpaUsage({
            scope: source.scope, authIndex, getGate: source.getGate, onFailure: handleFailure,
          }, owner.signal)
          if (!owner.isCurrent() || source.getGate()) return
          queryClient.setQueryData(cpaUsageQueryKey(queryKey, revision, authIndex), usage)
        }))
      }
    } finally {
      owner.finish()
      if (batchRequest.current === owner) batchRequest.current = null
      if (mounted.current) setRefreshingAll(false)
    }
  }

  const reloadImportSettings = async () => {
    if (await source.reloadImportSettings() && mounted.current) {
      cpaImport.close()
      setSelectionEpoch((epoch) => epoch + 1)
    }
  }

  const configured = Boolean(source.settings.data?.key_configured && source.settings.data.base_url)
  let gateMessage = ''
  if (source.gate?.code === 'CPA_AUTH_FAILED' || source.settings.data?.auth_failed_at) gateMessage = t('CPA rejected the management key')
  if (source.gate?.code === 'CPA_OUTCOME_UNKNOWN') gateMessage = t('CPA request outcome is unknown. Test the connection to resume.')

  return (
    <>
      <SectionPageLayout fixedContent stackActionsOnMobile>
        <SectionPageLayout.Breadcrumb>{props.sourceControl}</SectionPageLayout.Breadcrumb>
        <SectionPageLayout.Title>{t('Accounts')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <div className='flex flex-wrap gap-2'>
            <Button size='sm' variant='outline' disabled={!configured || source.list.isFetching || testing || saving || accounts.verificationActive || cpaImport.pending} onClick={() => void probeFromHeader()}>{testing ? t('Loading...') : t('Test CPA connection')}</Button>
            <Button size='sm' variant='outline' disabled={!configured || source.stopped || source.list.isFetching || testing || saving || refreshingAll || cpaImport.pending} onClick={() => { cpaImport.close(); setSelectionEpoch((epoch) => epoch + 1); void source.list.refetch() }}><RefreshCw className='size-3' aria-hidden='true' />{t('Refresh CPA credentials')}</Button>
            <Button size='sm' variant='outline' disabled={!configured || source.stopped || supported.length === 0 || testing || saving || refreshingAll || cpaImport.pending} onClick={() => void refreshAllUsage()}>{refreshingAll ? t('Loading...') : t('Refresh all usage')}</Button>
            <Button size='sm' variant='outline' disabled={testing || saving || source.settings.isLoading || source.settings.isError || cpaImport.pending} onClick={() => { cpaImport.close(); setSettingsOpen(true) }}><Settings2 className='size-3' aria-hidden='true' />{t('CPA settings')}</Button>
          </div>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <div className='flex h-full min-h-0 flex-col gap-3'>
            {gateMessage && <Alert variant='destructive'><AlertCircle className='size-4' aria-hidden='true' /><AlertDescription>{gateMessage}</AlertDescription></Alert>}
            {actionError && !gateMessage && <Alert variant='destructive'><AlertCircle className='size-4' aria-hidden='true' /><AlertDescription>{t(actionError)}</AlertDescription></Alert>}
            {source.importReloadRequired && cpaImport.state.phase === 'idle' && <Alert><AlertCircle className='size-4' aria-hidden='true' /><AlertDescription>{t('CPA settings changed. Reload settings before importing.')} <Button size='sm' variant='outline' disabled={source.settings.isFetching} onClick={() => void reloadImportSettings()}>{t('Reload CPA settings')}</Button></AlertDescription></Alert>}
            {source.settings.isError && <ErrorState title={t('Failed to load CPA settings')} onRetry={() => void source.settings.refetch()} />}
            {!source.settings.isError && !configured && !source.settings.isLoading && <Alert><Settings2 className='size-4' aria-hidden='true' /><AlertDescription>{t('Configure CPA to view credentials and plan usage.')}</AlertDescription></Alert>}
            {source.list.isError && !gateMessage && <ErrorState title={t('Failed to load CPA credentials')} onRetry={() => void source.list.refetch()} />}
            {(configured || source.settings.isLoading) && <CpaCredentialsTable
              key={selectionEpoch}
              items={items}
              queryKey={source.queryKey}
              revision={source.revision}
              scope={source.scope}
              stopped={source.stopped || testing || saving || refreshingAll}
              loading={source.settings.isLoading || source.list.isLoading && !source.stopped}
              fetching={source.list.isFetching}
              onFailure={source.captureFailure}
              importPending={cpaImport.pending}
              importDisabled={accounts.verificationActive || settingsOpen || source.importReloadRequired}
              onSelectionChange={cpaImport.close}
              onImport={cpaImport.start}
            />}
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      <CpaImportDialog state={cpaImport.state} onClose={cpaImport.close} onReloadSettings={() => void reloadImportSettings()} reloading={source.settings.isFetching} />
      {settingsOpen && source.settings.data && <CpaSettingsDialog
        key={source.revision}
        settings={source.settings.data}
        saving={saving}
        testing={testing}
        onClose={() => { accounts.cancelVerification(); setSettingsOpen(false) }}
        onSave={saveSettings}
        onTestConnection={probe}
      />}
    </>
  )
}
