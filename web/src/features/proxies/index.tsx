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
import { MoreHorizontal } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { Tabs, TabsContent } from '@/components/ui/tabs'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { deleteProxy, getAllProxyNodes } from './api'
import { ClashImportDialog } from './components/clash-import-dialog'
import { EgressManagement } from './components/egress-panels'
import { MihomoSettingsDialog } from './components/mihomo-settings-dialog'
import { ProxyBatchCreateDialog } from './components/proxy-batch-create-dialog'
import { ProxyDetailsDialog } from './components/proxy-details-dialog'
import { ProxyImportDialog } from './components/proxy-import-dialog'
import { ProxyMutateDrawer } from './components/proxy-mutate-drawer'
import { ProxySubscriptions } from './components/proxy-subscriptions'
import { ProxyTable } from './components/proxy-table'
import { ProxyTabsList } from './components/proxy-tabs-list'
import { ProxySessionProvider } from './hooks/proxy-session-provider'
import { useNodeSwitches } from './hooks/use-node-switches'
import { useProxyList } from './hooks/use-proxy-data'
import { useProxyQuality } from './hooks/use-proxy-quality'
import { runInSession, useProxySession } from './hooks/use-proxy-session'
import { useProxyTests } from './hooks/use-proxy-tests'
import { useSubscriptionRefresh } from './hooks/use-subscription-refresh'
import type { ClashImportResult, ProxySubscription, ProxyView } from './types'

type OpenDialog =
  | { kind: 'create' | 'batch-create' | 'import-proxies' | 'engine' }
  | { kind: 'edit' | 'delete'; proxy: ProxyView }
  | { kind: 'import-subscription'; subscription?: ProxySubscription }

function ProxyManagementBody() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const session = useProxySession()
  const [tab, setTab] = useState('proxies')
  const [dialog, setDialog] = useState<OpenDialog | null>(null)
  const [detailsId, setDetailsId] = useState<number | null>(null)
  const proxies = useProxyList()
  // The work belongs to the page: it goes on, and keeps its progress and
  // results, while another tab is open.
  const quality = useProxyQuality()
  const proxyTests = useProxyTests()
  const nodeTests = useProxyTests()
  const switches = useNodeSwitches()
  const refreshSubscriptions = useSubscriptionRefresh()

  const close = () => setDialog(null)
  const reload = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: session.queryKey }),
      queryClient.invalidateQueries({ queryKey: ['egress-catalog'] }),
    ])
  const finish = (nextTab: string) => {
    close()
    setTab(nextTab)
    void reload()
  }
  const remove = useMutation({
    mutationFn: (proxy: ProxyView) =>
      runInSession(session, undefined, (signal) =>
        deleteProxy(proxy.id, undefined, signal)
      ),
    onSuccess: () => {
      close()
      void queryClient.invalidateQueries({
        queryKey: [...session.queryKey, 'list'],
      })
    },
  })

  const showImported = async (
    result: ClashImportResult,
    enableNodes: boolean
  ) => {
    toast.success(t('Node subscription imported'))
    finish('subscriptions')
    if (!enableNodes) return
    try {
      const nodes = await runInSession(session, undefined, (signal) =>
        getAllProxyNodes(result.subscription_id, signal)
      )
      await switches.setMany(
        nodes.filter((node) => node.supported && !node.enabled),
        true
      )
    } catch (failure) {
      if (session.isCurrent()) {
        handleServerError(failure, t('Failed to load nodes'))
      }
    }
  }

  const details = proxies.data?.find((proxy) => proxy.id === detailsId)
  return (
    <>
      <SectionPageLayout fixedContent stackActionsOnMobile>
        <SectionPageLayout.Title>
          {t('Proxy management')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <div className='flex flex-wrap items-center gap-2'>
            <Button
              size='sm'
              variant='outline'
              onClick={() => setDialog({ kind: 'import-subscription' })}
            >
              {t('Import node subscription')}
            </Button>
            <Button size='sm' onClick={() => setDialog({ kind: 'create' })}>
              {t('Create proxy')}
            </Button>
            <DropdownMenu modal={false}>
              <DropdownMenuTrigger
                render={
                  <Button size='sm' variant='outline' aria-label={t('More')} />
                }
              >
                <MoreHorizontal className='size-4' aria-hidden='true' />
              </DropdownMenuTrigger>
              <DropdownMenuContent align='end' className='w-52'>
                <DropdownMenuItem
                  onClick={() => setDialog({ kind: 'import-proxies' })}
                >
                  {t('Import proxies')}
                </DropdownMenuItem>
                <DropdownMenuItem
                  onClick={() => setDialog({ kind: 'batch-create' })}
                >
                  {t('Batch create')}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem onClick={() => setDialog({ kind: 'engine' })}>
                  {t('Proxy engine settings')}
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <Tabs value={tab} onValueChange={setTab} className='h-full min-h-0'>
            <ProxyTabsList />
            <TabsContent
              value='proxies'
              className='min-h-0 overflow-y-auto sm:overflow-hidden'
            >
              <ProxyTable
                actions={{
                  tests: proxyTests,
                  quality,
                  onDetails: (proxy) => setDetailsId(proxy.id),
                  onEdit: (proxy) => setDialog({ kind: 'edit', proxy }),
                  onDelete: (proxy) => {
                    remove.reset()
                    setDialog({ kind: 'delete', proxy })
                  },
                }}
                onCreate={() => setDialog({ kind: 'create' })}
              />
            </TabsContent>
            <TabsContent
              value='subscriptions'
              className='min-h-0 overflow-y-auto'
            >
              <ProxySubscriptions
                work={{
                  tests: nodeTests,
                  quality,
                  switches,
                  refresh: refreshSubscriptions,
                }}
                onImport={(subscription) =>
                  setDialog({ kind: 'import-subscription', subscription })
                }
                onOpenEngine={() => setDialog({ kind: 'engine' })}
              />
            </TabsContent>
            <TabsContent
              value='egress'
              className='flex min-h-0 flex-col overflow-hidden'
            >
              <EgressManagement />
            </TabsContent>
          </Tabs>
        </SectionPageLayout.Content>
      </SectionPageLayout>
      {details && (
        <ProxyDetailsDialog
          proxy={details}
          quality={quality}
          onClose={() => setDetailsId(null)}
        />
      )}
      {(dialog?.kind === 'create' || dialog?.kind === 'edit') && (
        <ProxyMutateDrawer
          open
          proxy={dialog.kind === 'edit' ? dialog.proxy : undefined}
          onOpenChange={(open) => {
            if (!open) close()
          }}
          onSaved={() => finish('proxies')}
        />
      )}
      {dialog?.kind === 'import-subscription' && (
        <ClashImportDialog
          subscription={dialog.subscription}
          onClose={close}
          onImported={(result, enableNodes) =>
            void showImported(result, enableNodes)
          }
        />
      )}
      {dialog?.kind === 'batch-create' && (
        <ProxyBatchCreateDialog
          open
          onOpenChange={close}
          onCreated={() => finish('proxies')}
        />
      )}
      {dialog?.kind === 'import-proxies' && (
        <ProxyImportDialog
          open
          onOpenChange={close}
          onImported={() => finish('proxies')}
        />
      )}
      {dialog?.kind === 'engine' && (
        <MihomoSettingsDialog
          open
          onOpenChange={close}
          onSaved={() => {
            close()
            void reload()
          }}
          onChanged={() => void reload()}
        />
      )}
      <ConfirmDialog
        open={dialog?.kind === 'delete'}
        onOpenChange={(open) => {
          if (!open && !remove.isPending) close()
        }}
        title={t('Delete proxy {{name}}?', {
          name: dialog?.kind === 'delete' ? dialog.proxy.name : '',
        })}
        desc={t(
          'This proxy cannot be deleted while it is used by accounts or backups.'
        )}
        destructive
        confirmText={t('Delete')}
        isLoading={remove.isPending}
        handleConfirm={() => {
          if (dialog?.kind === 'delete') remove.mutate(dialog.proxy)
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
