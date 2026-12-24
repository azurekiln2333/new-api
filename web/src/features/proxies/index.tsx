import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ROLE } from '@/lib/roles'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { deleteProxy, getMihomoSettings, getProxies, testProxy } from './api'
import { ClashImportDialog } from './components/clash-import-dialog'
import { EgressManagement } from './components/egress-panels'
import { MihomoSettingsDialog } from './components/mihomo-settings-dialog'
import { ProxyBatchCreateDialog } from './components/proxy-batch-create-dialog'
import { ProxyCheckDialog } from './components/proxy-check-dialog'
import { ProxyClusterEngineRow } from './components/proxy-cluster-engine-row'
import { ProxyDetailsDialog } from './components/proxy-details-dialog'
import { ProxyImportDialog } from './components/proxy-import-dialog'
import { ProxyMutateDrawer } from './components/proxy-mutate-drawer'
import { ProxySubscriptions } from './components/proxy-subscriptions'
import { ProxyTable } from './components/proxy-table'
import { ProxySessionProvider } from './hooks/proxy-session-provider'
import { useProxySession } from './hooks/use-proxy-session'
import type { ProxyView } from './types'

function ProxyManagementBody() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const session = useProxySession()
  const [tab, setTab] = useState('proxies')
  const [selected, setSelected] = useState<ProxyView | null>(null)
  const [editing, setEditing] = useState<ProxyView | null>(null)
  const [createOpen, setCreateOpen] = useState(false)
  const [batchCreateOpen, setBatchCreateOpen] = useState(false)
  const [proxyImportOpen, setProxyImportOpen] = useState(false)
  const [importOpen, setImportOpen] = useState(false)
  const [checking, setChecking] = useState<{
    proxy: ProxyView
    kind: 'quality'
  } | null>(null)
  const [mihomoOpen, setMihomoOpen] = useState(false)
  const [deleting, setDeleting] = useState<ProxyView | null>(null)
  const [deleteProofRequested, setDeleteProofRequested] = useState(false)
  const [testingAll, setTestingAll] = useState(false)
  const [testAllProgress, setTestAllProgress] = useState<{
    done: number
    total: number
  } | null>(null)
  const [testAllNotice, setTestAllNotice] = useState('')
  const testAllController = useRef<AbortController | null>(null)
  useEffect(
    () => () => {
      testAllController.current?.abort()
    },
    []
  )
  const mihomo = useQuery({
    queryKey: [...session.queryKey, 'mihomo-settings'],
    queryFn: async ({ signal }) => {
      const request = session.beginRequest(signal)
      try {
        const settings = await getMihomoSettings(request.signal)
        if (!session.isCurrent()) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return settings
      } finally {
        request.finish()
      }
    },
  })
  const remove = useMutation({
    mutationFn: async (proxy: ProxyView) => {
      setDeleteProofRequested(true)
      const authorized = await session.authorize('delete', [proxy.id])
      if (session.isCurrent()) setDeleteProofRequested(false)
      if (!authorized) return false
      try {
        if (!session.isCurrent()) return false
        await deleteProxy(proxy.id, authorized.proof, authorized.request.signal)
        return session.isCurrent()
      } finally {
        authorized.request.finish()
      }
    },
    onSettled: () => {
      if (session.isCurrent()) setDeleteProofRequested(false)
    },
    onSuccess: (removed) => {
      if (!removed || !session.isCurrent()) return
      setDeleting(null)
      void queryClient.invalidateQueries({
        queryKey: [...session.queryKey, 'list'],
      })
    },
  })
  const refresh = () =>
    queryClient.invalidateQueries({ queryKey: session.queryKey })
  const testAllProxies = async () => {
    if (testingAll || !mihomoEnabled || !session.isCurrent()) return
    const controller = new AbortController()
    testAllController.current = controller
    setTestingAll(true)
    setTestAllNotice('')
    setTestAllProgress(null)
    const request = session.beginRequest(controller.signal)
    try {
      const first = await getProxies({ p: 1, page_size: 100 }, request.signal)
      const proxies = [...first.items]
      for (let next = 2; proxies.length < first.total; next++) {
        const page = await getProxies(
          { p: next, page_size: 100 },
          request.signal
        )
        if (page.items.length === 0) break
        proxies.push(...page.items)
      }
      if (!session.isCurrent() || controller.signal.aborted) return
      const testable = proxies.filter(
        (proxy) => proxy.selectable && !proxy.node_id
      )
      setTestAllProgress({ done: 0, total: testable.length })
      let passed = 0
      let failed = 0
      let next = 0
      let done = 0
      const worker = async () => {
        for (;;) {
          if (controller.signal.aborted || !session.isCurrent()) return
          const index = next++
          if (index >= testable.length) return
          const proxy = testable[index]
          try {
            const result = await testProxy(proxy.id, controller.signal)
            if (result.success) passed++
            else failed++
          } catch {
            if (controller.signal.aborted) return
            failed++
          }
          done++
          if (session.isCurrent() && !controller.signal.aborted) {
            setTestAllProgress({ done, total: testable.length })
          }
        }
      }
      await Promise.all(
        Array.from({ length: Math.min(4, testable.length) }, () => worker())
      )
      if (!session.isCurrent() || controller.signal.aborted) return
      await queryClient.invalidateQueries({
        queryKey: [...session.queryKey, 'list'],
      })
      setTestAllNotice(
        t('Test all finished: {{passed}} passed, {{failed}} failed', {
          passed,
          failed,
        })
      )
    } catch (failure) {
      if (session.isCurrent() && !controller.signal.aborted) {
        setTestAllNotice(
          getServerErrorMessage(failure, t('Failed to test proxies'))
        )
      }
    } finally {
      request.finish()
      if (testAllController.current === controller) {
        testAllController.current = null
      }
      if (session.isCurrent()) {
        setTestingAll(false)
        setTestAllProgress(null)
      }
    }
  }
  const mihomoEnabled = mihomo.data?.controller_url.trim() !== ''
  return (
    <>
      <SectionPageLayout fixedContent stackActionsOnMobile>
        <SectionPageLayout.Title>{t('Proxies')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <Button variant='outline' onClick={() => setMihomoOpen(true)}>
            {t('Proxy engine settings')}
          </Button>
          {tab === 'subscriptions' && (
            <Button onClick={() => setImportOpen(true)}>
              {t('Import node subscription')}
            </Button>
          )}
          {tab === 'proxies' && (
            <>
              <Button
                variant='outline'
                disabled={testingAll || !mihomoEnabled}
                onClick={() => void testAllProxies()}
              >
                {t(testingAll ? 'Testing...' : 'Test all')}
              </Button>
              <Button
                variant='outline'
                onClick={() => setProxyImportOpen(true)}
              >
                {t('Import proxies')}
              </Button>
              <Button
                variant='outline'
                onClick={() => setBatchCreateOpen(true)}
              >
                {t('Batch create')}
              </Button>
              <Button onClick={() => setCreateOpen(true)}>
                {t('Create proxy')}
              </Button>
            </>
          )}
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <div className='flex h-full min-h-0 flex-col gap-3'>
            {mihomo.isError && (
              <p role='alert' className='text-destructive text-sm'>
                {t('Failed to load engine settings')}
              </p>
            )}
            <Tabs value={tab} onValueChange={setTab} className='min-h-0 flex-1'>
              <TabsList aria-label={t('Proxy management')}>
                <TabsTrigger value='proxies'>{t('Proxies')}</TabsTrigger>
                <TabsTrigger value='subscriptions'>
                  {t('Subscriptions')}
                </TabsTrigger>
                <TabsTrigger value='egress'>{t('IP / Egress')}</TabsTrigger>
              </TabsList>
              <TabsContent value='proxies' className='min-h-0'>
                {testingAll && testAllProgress && (
                  <p
                    role='status'
                    aria-live='polite'
                    className='text-muted-foreground text-sm'
                    data-testid='test-all-progress'
                  >
                    {t('Testing {{done}} of {{total}}', {
                      done: testAllProgress.done,
                      total: testAllProgress.total,
                    })}
                  </p>
                )}
                {testAllNotice && (
                  <p role='status' className='text-muted-foreground text-sm'>
                    {testAllNotice}
                  </p>
                )}
                <ProxyTable
                  onDetails={setSelected}
                  onEdit={setEditing}
                  onDelete={(proxy) => {
                    remove.reset()
                    setDeleting(proxy)
                  }}
                  onCheckDialog={(proxy) =>
                    setChecking({ proxy, kind: 'quality' })
                  }
                />
              </TabsContent>
              <TabsContent
                value='subscriptions'
                className='flex min-h-0 flex-col gap-3 overflow-y-auto'
              >
                <ProxyClusterEngineRow onOpen={() => setMihomoOpen(true)} />
                <ProxySubscriptions
                  onOpenEngineSettings={() => setMihomoOpen(true)}
                />
              </TabsContent>
              <TabsContent
                value='egress'
                className='flex min-h-0 flex-col overflow-hidden'
              >
                <EgressManagement />
              </TabsContent>
            </Tabs>
          </div>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      {selected && (
        <ProxyDetailsDialog
          proxy={selected}
          onClose={() => setSelected(null)}
        />
      )}
      {(createOpen || editing !== null) && (
        <ProxyMutateDrawer
          open
          proxy={editing ?? undefined}
          onOpenChange={(open) => {
            if (!open) {
              setCreateOpen(false)
              setEditing(null)
            }
          }}
          onSaved={() => {
            setCreateOpen(false)
            setEditing(null)
            void refresh()
          }}
        />
      )}
      {importOpen && (
        <ClashImportDialog
          open
          onOpenChange={setImportOpen}
          onImported={() => {
            setImportOpen(false)
            void refresh()
          }}
        />
      )}
      {batchCreateOpen && (
        <ProxyBatchCreateDialog
          open
          onOpenChange={setBatchCreateOpen}
          onCreated={() => {
            setBatchCreateOpen(false)
            void refresh()
          }}
        />
      )}
      {proxyImportOpen && (
        <ProxyImportDialog
          open
          onOpenChange={setProxyImportOpen}
          onImported={() => {
            setProxyImportOpen(false)
            void refresh()
          }}
        />
      )}
      <ProxyCheckDialog
        proxy={checking?.proxy ?? null}
        kind={checking?.kind ?? null}
        onClose={() => setChecking(null)}
      />
      {mihomoOpen && (
        <MihomoSettingsDialog
          open
          onOpenChange={setMihomoOpen}
          onSaved={() => {
            setMihomoOpen(false)
            void refresh()
          }}
          onChanged={() => void refresh()}
        />
      )}
      <ConfirmDialog
        open={deleting !== null && !deleteProofRequested}
        onOpenChange={(open) => {
          if (!open && !remove.isPending) setDeleting(null)
        }}
        title={t('Delete proxy {{name}}?', { name: deleting?.name ?? '' })}
        desc={t(
          'This proxy cannot be deleted while it is used by accounts or backups.'
        )}
        destructive
        confirmText={t('Delete')}
        isLoading={remove.isPending}
        handleConfirm={() => {
          if (deleting) remove.mutate(deleting)
        }}
      >
        {remove.isError && (
          <p role='alert' className='text-destructive text-sm'>
            {getServerErrorMessage(remove.error, t('Failed to delete proxy'))}
          </p>
        )}
      </ConfirmDialog>
    </>
  )
}

export function Proxies() {
  const user = useAuthStore((state) => state.auth.user)
  const sid = useAuthStore((state) => state.auth.session?.sid)
  const identity = `${user?.id ?? 0}:${user?.role ?? 0}:${sid ?? ''}`
  if (user?.role !== ROLE.SUPER_ADMIN || !sid) return null
  return (
    <ProxySessionProvider key={identity} identity={identity}>
      <ProxyManagementBody />
    </ProxySessionProvider>
  )
}
