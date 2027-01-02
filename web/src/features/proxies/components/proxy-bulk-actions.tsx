import { useMutation, useQueryClient } from '@tanstack/react-query'
import type { Table } from '@tanstack/react-table'
import { Download, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { DataTableBulkActions } from '@/components/data-table'
import { Button } from '@/components/ui/button'
import { handleServerError } from '@/lib/handle-server-error'

import { batchDeleteProxies, exportProxies } from '../api'
import { useProxySession } from '../hooks/use-proxy-session'
import type { ProxyView } from '../types'

export function ProxyBulkActions(props: { table: Table<ProxyView> }) {
  const { t } = useTranslation()
  const session = useProxySession()
  const client = useQueryClient()
  const [deleteOpen, setDeleteOpen] = useState(false)
  const selected = props.table
    .getFilteredSelectedRowModel()
    .rows.map((row) => row.original)
  const ids = selected.map((proxy) => proxy.id).sort((a, b) => a - b)
  const contentToCopy = selected
    .map((proxy) => `${proxy.protocol}://${proxy.host}:${proxy.port}`)
    .join('\n')
  const removal = useMutation({
    mutationFn: async () => {
      const authorized = await session.authorize('batch_delete', ids)
      if (!authorized) return false
      try {
        if (!session.isCurrent()) return false
        await batchDeleteProxies(
          ids,
          authorized.proof,
          authorized.request.signal
        )
        return session.isCurrent()
      } finally {
        authorized.request.finish()
      }
    },
    onSuccess: (removed) => {
      if (!removed || !session.isCurrent()) return
      props.table.resetRowSelection()
      setDeleteOpen(false)
      void client.invalidateQueries({ queryKey: session.queryKey })
    },
    onError: (failure) => {
      if (session.isCurrent()) {
        handleServerError(failure, t('Failed to delete proxies'))
      }
    },
  })

  const doExport = async () => {
    const authorized = await session.authorize('export', ids)
    if (!authorized) return
    try {
      if (session.isCurrent()) {
        await exportProxies(ids, authorized.proof, authorized.request.signal)
      }
    } catch (failure) {
      if (session.isCurrent()) {
        handleServerError(failure, t('Failed to export proxies'))
      }
    } finally {
      authorized.request.finish()
    }
  }

  return (
    <>
      <DataTableBulkActions
        table={props.table}
        entityName={t('proxy')}
        placement='toolbar'
      >
        <CopyButton
          value={contentToCopy}
          variant='outline'
          size='sm'
          tooltip={t('Copy selected proxies')}
          successTooltip={t('Copied!')}
          aria-label={t('Copy selected proxies')}
        >
          {t('Copy')}
        </CopyButton>
        <Button
          variant='outline'
          size='sm'
          aria-label={t('Export selected proxies')}
          onClick={() => void doExport()}
        >
          <Download aria-hidden='true' />
          {t('Export')}
        </Button>
        <Button
          variant='destructive'
          size='sm'
          aria-label={t('Delete selected proxies')}
          disabled={removal.isPending}
          onClick={() => setDeleteOpen(true)}
        >
          <Trash2 aria-hidden='true' />
          {t('Delete')}
        </Button>
      </DataTableBulkActions>
      <ConfirmDialog
        open={deleteOpen}
        onOpenChange={(open) => {
          if (!removal.isPending) setDeleteOpen(open)
        }}
        title={t('Delete {{count}} proxies?', { count: selected.length })}
        desc={t('This cannot be undone.')}
        destructive
        isLoading={removal.isPending}
        confirmText={t('Delete')}
        handleConfirm={() => removal.mutate()}
      >
        {removal.isError && (
          <p role='alert' className='text-destructive text-sm'>
            {t('Failed to delete proxies')}
          </p>
        )}
      </ConfirmDialog>
    </>
  )
}
