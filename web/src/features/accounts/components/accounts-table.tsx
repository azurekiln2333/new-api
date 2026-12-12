import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { getRouteApi, useRouterState } from '@tanstack/react-router'
import type { RowSelectionState } from '@tanstack/react-table'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import {
  DataTableBulkActions,
  DataTablePage,
  DataTableRow,
  useDataTable,
} from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { useRowDetails } from '@/hooks/use-row-details'
import { useTableUrlState } from '@/hooks/use-table-url-state'
import { handleServerError } from '@/lib/handle-server-error'

import {
  clearAccountErrors,
  deleteAccounts,
  getAccounts,
  refreshAccountUsage,
  testAccount,
  updateAccountCredentials,
} from '../api'
import { useAccountRequestScope } from '../hooks/use-account-request-scope'
import { useAccounts } from '../hooks/use-accounts'
import type { Account, AccountUsage } from '../types'
import { AccountUsageCell } from './account-usage-cell'
import { useAccountsColumns } from './accounts-columns'
import { AccountsDetailsDialog } from './accounts-details-dialog'
import { AccountsExportDialog } from './accounts-export-dialog'
import { AccountsImportDialog } from './accounts-import-dialog'
import { AccountsMutateDrawer } from './accounts-mutate-drawer'

const route = getRouteApi('/_authenticated/accounts/')
const emptyAccounts: Account[] = []

export function AccountsTable(props: { sourceControl?: ReactNode }) {
  const search = route.useSearch()
  const locationKey = useRouterState({
    select: (state) => state.location.state.__TSR_key,
  })
  const pageKey = JSON.stringify([locationKey, search])
  return (
    <AccountsTableContent key={pageKey} sourceControl={props.sourceControl} />
  )
}

function AccountsTableContent(props: { sourceControl?: ReactNode }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const scope = useAccountRequestScope()
  const { authorize, verificationActive } = useAccounts()
  const [editor, setEditor] = useState<Account | 'create' | null>(null)
  const [importOpen, setImportOpen] = useState(false)
  const [deleteTargets, setDeleteTargets] = useState<Account[] | null>(null)
  const [exportTargets, setExportTargets] = useState<number[] | null>(null)
  const [credentialTargets, setCredentialTargets] = useState<number[] | null>(
    null
  )
  const [credentialJSON, setCredentialJSON] = useState('')
  const [clearFields, setClearFields] = useState('')
  const [credentialError, setCredentialError] = useState('')
  const [testResult, setTestResult] = useState<{
    account: Account
    snapshot: AccountUsage
  } | null>(null)
  const lastAttempt = useRef(new Set<number>())
  const refreshRequest = useRef<ReturnType<typeof scope.begin> | null>(null)
  const state = useTableUrlState({
    search: route.useSearch(),
    navigate: route.useNavigate(),
    pagination: { defaultPageSize: 20 },
    globalFilter: { enabled: true, key: 'filter' },
    columnFilters: [
      { columnId: 'platform', searchKey: 'platform', type: 'array' },
      { columnId: 'type', searchKey: 'type', type: 'array' },
      { columnId: 'status', searchKey: 'status', type: 'array' },
    ],
  })
  const filters = Object.fromEntries(
    state.columnFilters.map((filter) => [
      filter.id,
      (filter.value as string[])[0],
    ])
  )
  const params = {
    p: state.pagination.pageIndex + 1,
    page_size: Math.min(state.pagination.pageSize, 100),
    keyword: state.globalFilter,
    platform: filters.platform,
    type: filters.type,
    status: filters.status,
  }
  const selectionScope = JSON.stringify(params)
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const query = useQuery({
    queryKey: [...scope.queryKey, params],
    queryFn: ({ signal }) => getAccounts(params, signal),
    enabled: scope.queryKey[2] === 100,
  })
  const accounts = query.data?.items ?? emptyAccounts
  const currentAccounts = useRef(accounts)
  currentAccounts.current = accounts
  const details = useRowDetails(accounts, JSON.stringify(params))
  const refresh = useMutation({
    mutationFn: async (ids: number[]) => {
      const owner = scope.begin()
      refreshRequest.current?.abort()
      refreshRequest.current = owner
      try {
        // Four concurrent quota reads; page/session disposal also stops later
        // batches from dispatching with another viewer's authentication.
        for (
          let offset = 0;
          offset < ids.length && owner.isCurrent();
          offset += 4
        ) {
          const results = await Promise.allSettled(
            ids
              .slice(offset, offset + 4)
              .map((id) => refreshAccountUsage(id, owner.signal))
          )
          if (owner.isCurrent()) {
            const failure = results.find(
              (result) => result.status === 'rejected'
            )
            if (failure?.status === 'rejected') {
              handleServerError(failure.reason)
            }
          }
        }
        if (owner.isCurrent()) {
          await client.invalidateQueries({ queryKey: scope.queryKey })
        }
      } finally {
        owner.finish()
      }
    },
    meta: { errorToast: false },
  })
  const refreshUsage = refresh.mutate
  useEffect(() => {
    if (refresh.isPending) return
    const stale = accounts.filter((account) => {
      const supported =
        (account.platform === 'anthropic' &&
          ['oauth', 'setup-token'].includes(account.type)) ||
        (account.platform === 'openai' && account.type === 'oauth') ||
        ['cnb', 'codebuddy', 'workbuddy'].includes(account.platform)
      return (
        supported &&
        Date.now() / 1000 - account.usage_fetched_at > 300 &&
        !lastAttempt.current.has(account.id)
      )
    })
    if (!stale.length) return
    stale.forEach((account) => lastAttempt.current.add(account.id))
    refreshUsage(stale.map((account) => account.id))
  }, [accounts, refresh.isPending, refreshUsage])
  useEffect(() => () => refreshRequest.current?.abort(), [selectionScope])

  const deletion = useMutation({
    mutationFn: async (targets: Account[]) => {
      const owner = scope.begin()
      try {
        const ids = targets.map((account) => account.id)
        const proof = await authorize('delete', ids)
        if (!proof || !owner.isCurrent()) return
        await deleteAccounts(ids, proof, owner.signal)
        if (!owner.isCurrent()) return
        setDeleteTargets(null)
        table.resetRowSelection()
        await client.invalidateQueries({ queryKey: scope.queryKey })
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
      } finally {
        owner.finish()
      }
    },
    retry: false,
    meta: { errorToast: false },
  })
  const clearError = useMutation({
    mutationFn: async (ids: number[]) => {
      const owner = scope.begin()
      try {
        await clearAccountErrors(ids, owner.signal)
        if (owner.isCurrent()) {
          await client.invalidateQueries({ queryKey: scope.queryKey })
        }
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
      } finally {
        owner.finish()
      }
    },
    meta: { errorToast: false },
  })
  const testing = useMutation({
    mutationFn: async (account: Account) => {
      const owner = scope.begin()
      try {
        const snapshot = await testAccount(account.id, owner.signal)
        if (!owner.isCurrent() || !currentAccounts.current.includes(account)) {
          return
        }
        setTestResult({ account, snapshot })
        await client.invalidateQueries({ queryKey: scope.queryKey })
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
      } finally {
        owner.finish()
      }
    },
    meta: { errorToast: false },
  })
  const credentialUpdate = useMutation({
    mutationFn: async () => {
      const raw = credentialJSON || '{}'
      try {
        const parsed: unknown = JSON.parse(raw)
        if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
          throw new Error('invalid object')
        }
      } catch {
        setCredentialError(t('Credentials must be a JSON object'))
        return
      }
      const owner = scope.begin()
      try {
        const ids = credentialTargets ?? []
        const clear = clearFields
          .split(',')
          .map((key) => key.trim())
          .filter(Boolean)
        const proof = await authorize('update-credentials', ids)
        if (!proof || !owner.isCurrent()) return
        const result = await updateAccountCredentials(
          ids,
          raw,
          clear,
          proof,
          owner.signal
        )
        if (!owner.isCurrent()) return
        void client.invalidateQueries({ queryKey: scope.queryKey })
        if (result.some((entry) => !entry.success)) {
          setCredentialError(t('Failed to update account credentials'))
          return
        }
        setCredentialTargets(null)
        setCredentialJSON('')
        setClearFields('')
        setCredentialError('')
      } catch (error) {
        if (owner.isCurrent()) handleServerError(error)
      } finally {
        owner.finish()
      }
    },
    retry: false,
    meta: { errorToast: false },
  })
  const columns = useAccountsColumns({
    onEdit: setEditor,
    onDelete: (account) => setDeleteTargets([account]),
    onTest: (account) => testing.mutate(account),
  })
  const { table } = useDataTable({
    data: accounts,
    columns,
    ...state,
    rowSelection,
    onRowSelectionChange: setRowSelection,
    manualPagination: true,
    manualFiltering: true,
    enableRowSelection: true,
    getRowId: (account) => String(account.id),
    totalCount: query.data?.total ?? 0,
  })
  const selected = table
    .getFilteredSelectedRowModel()
    .rows.map((row) => row.original)
  const selectedIDs = selected.map((account) => account.id)
  const visibleIDs = accounts.map((account) => account.id)
  const closeCredentials = () => {
    if (credentialUpdate.isPending) return
    setCredentialTargets(null)
    setCredentialJSON('')
    setClearFields('')
    setCredentialError('')
  }

  return (
    <>
      <SectionPageLayout fixedContent stackActionsOnMobile>
        <SectionPageLayout.Title>{t('Accounts')}</SectionPageLayout.Title>
        <SectionPageLayout.Breadcrumb>
          {props.sourceControl}
        </SectionPageLayout.Breadcrumb>
        <SectionPageLayout.Actions>
          <div className='flex flex-wrap gap-2'>
            <Button
              size='sm'
              variant='outline'
              disabled={refresh.isPending || accounts.length === 0}
              onClick={() => refresh.mutate(visibleIDs)}
            >
              {t('Refresh usage')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              onClick={() => setImportOpen(true)}
            >
              {t('Import accounts')}
            </Button>
            <Button
              size='sm'
              variant='outline'
              disabled={accounts.length === 0}
              onClick={() =>
                setExportTargets(selectedIDs.length ? selectedIDs : visibleIDs)
              }
            >
              {t('Export accounts')}
            </Button>
            <Button size='sm' onClick={() => setEditor('create')}>
              {t('Create account')}
            </Button>
          </div>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          {query.isError ? (
            <ErrorState
              title={t('Failed to load accounts')}
              onRetry={() => {
                void query.refetch()
              }}
            />
          ) : (
            <div
              className='h-full min-h-0'
              onClick={details.onClick}
              onKeyDown={details.onKeyDown}
            >
              <DataTablePage
                table={table}
                columns={columns}
                isLoading={query.isLoading}
                isFetching={query.isFetching}
                emptyTitle={t('No accounts found')}
                emptyDescription={t(
                  'Create or import an account to view plan usage.'
                )}
                applyHeaderSize
                showMobileBulkActions
                mobileProps={{
                  enableRowSelection: true,
                  getRowProps: (row) => ({
                    ...details.getRowProps(
                      row.original,
                      `${t('Details')} #${row.original.id}: ${row.original.name}`
                    ),
                    role: 'group',
                  }),
                }}
                toolbarProps={{
                  searchPlaceholder: t('Filter by name...'),
                  searchDebounceMs: 400,
                  filters: [
                    {
                      columnId: 'platform',
                      title: t('Platform'),
                      singleSelect: true,
                      options: [
                        { value: 'anthropic', label: 'Claude' },
                        { value: 'openai', label: 'Codex' },
                      ],
                    },
                    {
                      columnId: 'type',
                      title: t('Type'),
                      singleSelect: true,
                      options: [
                        { value: 'oauth', label: 'OAuth' },
                        { value: 'setup-token', label: t('Setup token') },
                        { value: 'apikey', label: t('API Key') },
                        { value: 'upstream', label: t('Upstream') },
                      ],
                    },
                    {
                      columnId: 'status',
                      title: t('Status'),
                      singleSelect: true,
                      options: [
                        { value: 'active', label: t('Active') },
                        { value: 'disabled', label: t('Disabled') },
                        { value: 'error', label: t('Error') },
                      ],
                    },
                  ],
                }}
                renderRow={(row, helpers) => (
                  <DataTableRow
                    key={row.id}
                    row={row}
                    {...details.getRowProps(
                      row.original,
                      `${t('Details')} #${row.original.id}: ${row.original.name}`
                    )}
                    className='cursor-pointer focus-visible:ring-2 focus-visible:outline-none focus-visible:ring-inset'
                    getColumnClassName={(id) => helpers.getCellClassName(id)}
                    cellRenderColumns={table.options.columns}
                  />
                )}
                bulkActions={
                  <DataTableBulkActions
                    table={table}
                    entityName={t('Accounts')}
                    placement='inline'
                  >
                    <Button
                      size='sm'
                      variant='outline'
                      disabled={refresh.isPending}
                      onClick={() => refresh.mutate(selectedIDs)}
                    >
                      {t('Refresh usage')}
                    </Button>
                    <Button
                      size='sm'
                      variant='outline'
                      disabled={clearError.isPending}
                      onClick={() => clearError.mutate(selectedIDs)}
                    >
                      {t('Clear errors')}
                    </Button>
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() => {
                        setCredentialError('')
                        setCredentialJSON('')
                        setClearFields('')
                        setCredentialTargets(selectedIDs)
                      }}
                    >
                      {t('Update credentials')}
                    </Button>
                    <Button
                      size='sm'
                      variant='destructive'
                      onClick={() => setDeleteTargets(selected)}
                    >
                      {t('Delete selected accounts')}
                    </Button>
                  </DataTableBulkActions>
                }
              />
            </div>
          )}
        </SectionPageLayout.Content>
      </SectionPageLayout>
      {editor && (
        <AccountsMutateDrawer
          key={editor === 'create' ? 'create' : editor.id}
          account={editor === 'create' ? undefined : editor}
          onClose={() => setEditor(null)}
        />
      )}
      {importOpen && (
        <AccountsImportDialog onClose={() => setImportOpen(false)} />
      )}
      {details.detail && (
        <AccountsDetailsDialog
          account={details.detail}
          onClose={details.close}
        />
      )}
      <ConfirmDialog
        open={deleteTargets !== null && !verificationActive}
        onOpenChange={(open) => {
          if (!open && !deletion.isPending) setDeleteTargets(null)
        }}
        destructive
        title={t('Delete {{count}} accounts?', {
          count: deleteTargets?.length ?? 0,
        })}
        desc={t('This action cannot be undone.')}
        isLoading={deletion.isPending}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (deleteTargets) deletion.mutate(deleteTargets)
        }}
      />
      <AccountsExportDialog
        open={exportTargets !== null}
        onOpenChange={(open) => {
          if (!open) setExportTargets(null)
        }}
        accountIds={exportTargets ?? []}
        onExported={() => setExportTargets(null)}
      />
      {credentialTargets && (
        <Dialog
          open
          modal={!verificationActive}
          title={t('Update credentials')}
          onOpenChange={(open) => {
            if (!open) closeCredentials()
          }}
          footer={
            <>
              <Button
                variant='outline'
                disabled={credentialUpdate.isPending}
                onClick={closeCredentials}
              >
                {t('Cancel')}
              </Button>
              <Button
                disabled={credentialUpdate.isPending}
                onClick={() => credentialUpdate.mutate()}
              >
                {t('Save changes')}
              </Button>
            </>
          }
        >
          <div className='space-y-3'>
            <Label htmlFor='account-credentials-json'>
              {t('Credentials JSON')}
            </Label>
            <Textarea
              id='account-credentials-json'
              autoComplete='off'
              spellCheck={false}
              disabled={credentialUpdate.isPending}
              value={credentialJSON}
              onChange={(event) => setCredentialJSON(event.target.value)}
            />
            <Label htmlFor='account-clear-fields'>
              {t('Clear credential fields')}
            </Label>
            <Input
              id='account-clear-fields'
              disabled={credentialUpdate.isPending}
              value={clearFields}
              onChange={(event) => setClearFields(event.target.value)}
            />
            <p className='text-muted-foreground text-sm'>
              {t(
                'Separate field names with commas. Blank credential values keep saved values.'
              )}
            </p>
            {credentialError && (
              <p role='alert' className='text-destructive'>
                {credentialError}
              </p>
            )}
          </div>
        </Dialog>
      )}
      {testResult && (
        <Dialog
          open
          title={t('Account test')}
          onOpenChange={(open) => {
            if (!open) setTestResult(null)
          }}
          footer={
            <Button variant='outline' onClick={() => setTestResult(null)}>
              {t('Close')}
            </Button>
          }
        >
          <p className='mb-3 text-sm'>
            {t('Test reads the provider quota endpoint.')}
          </p>
          <AccountUsageCell
            account={testResult.account}
            snapshot={testResult.snapshot}
          />
        </Dialog>
      )}
    </>
  )
}
