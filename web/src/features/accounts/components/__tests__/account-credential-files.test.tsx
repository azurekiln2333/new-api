import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosError, type AxiosAdapter } from 'axios'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { AuthOperationError } from '@/lib/secure-verification'
import { useAuthStore } from '@/stores/auth-store'

import { importAccounts } from '../../api'
import {
  ACCOUNT_CREDENTIAL_SOURCE_OPTIONS,
  credentialExportOperation,
  credentialImportOperation,
  exportCredentialFiles,
  getCredentialExportFilename,
  getCredentialFileAccept,
  getCredentialFileSelectionError,
  getCredentialRequestErrorMessage,
  importCredentialFiles,
} from '../../lib/credential-files'
import { AccountsExportDialog } from '../accounts-export-dialog'
import {
  AccountsImportCredentialResult,
  AccountsImportDialog,
  AccountsImportResult,
} from '../accounts-import-dialog'
import { AccountsProvider } from '../accounts-provider'

const clients: QueryClient[] = []
const originalAdapter = api.defaults.adapter
const proofToken = 'synthetic-one-use-proof'
const imported = {
  created: 1,
  failed: 0,
  items: [
    { index: 0, source: 'cliproxy-auth-files', success: true, account_id: 41 },
  ],
}
const exported = {
  data: new Blob(['synthetic export bytes'], { type: 'application/json' }),
  headers: { 'content-disposition': 'attachment; filename="account.json"' },
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((accept, fail) => {
    resolve = accept
    reject = fail
  })
  return { promise, resolve, reject }
}

function renderDialog(kind: 'import' | 'export', ids = [17]) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  const onClose = vi.fn()
  const onOpenChange = vi.fn()
  const onExported = vi.fn()
  const content = (open: boolean, accountIds: number[]) => (
    <QueryClientProvider client={client}>
      <AccountsProvider>
        {kind === 'import' ? (
          <AccountsImportDialog onClose={onClose} />
        ) : (
          <AccountsExportDialog
            open={open}
            onOpenChange={onOpenChange}
            accountIds={accountIds}
            onExported={onExported}
          />
        )}
      </AccountsProvider>
    </QueryClientProvider>
  )
  return {
    ...render(content(true, ids)),
    client,
    onClose,
    onOpenChange,
    onExported,
    content,
  }
}

function mockTransport(method: 'session' | 'password' = 'session') {
  let proofs = 0
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'admin.account.manage',
            methods: [{ method, available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    return exported
  })
  const post = vi.spyOn(api, 'post').mockImplementation(async (url) => {
    if (url === '/api/verify') {
      const token = proofs++ === 0 ? proofToken : `${proofToken}-${proofs}`
      return {
        data: {
          success: true,
          data: {
            proof_token: token,
            scope: 'admin.account.manage',
            method,
            expires_at: Math.floor(Date.now() / 1000) + 300,
          },
        },
      }
    }
    if (url === '/api/account/import/credentials') {
      return { data: { success: true, data: imported } }
    }
    return {
      data: {
        success: true,
        data: {
          proxy_created: 0,
          proxy_reused: 0,
          proxy_failed: 0,
          account_created: 1,
          account_failed: 0,
        },
      },
    }
  })
  return { get, post }
}

function credentialFile(name = 'private-account.json') {
  return new File(
    [
      '{"type":"claude","access_token":"synthetic-import-access","large":9007199254740993}',
    ],
    name,
    { type: 'application/json' }
  )
}

async function selectImport(
  source = 'cliproxy-auth-files',
  files = [credentialFile()]
) {
  const user = userEvent.setup({ applyAccept: false })
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Import source' }),
    source
  )
  await user.upload(screen.getByLabelText('Credential files'), files)
  return user
}

async function confirmExport(source = 'native-account-json') {
  const user = userEvent.setup()
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Credential export format' }),
    source
  )
  await user.click(screen.getByRole('button', { name: 'Export credentials' }))
  const confirmation = await screen.findByRole('alertdialog', {
    name: 'Export account credentials?',
  })
  await user.click(
    within(confirmation).getByRole('button', { name: 'Download' })
  )
  return user
}

beforeEach(() => {
  useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  vi.stubGlobal(
    'URL',
    class extends URL {
      static createObjectURL = vi.fn(() => 'blob:synthetic')
      static revokeObjectURL = vi.fn()
    }
  )
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(
    () => undefined
  )
})

afterEach(() => {
  api.defaults.adapter = originalAdapter
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  sessionStorage.clear()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test.each(['native-account-json', 'cnb2api-panel', 'zcode2api'] as const)(
  '%s allows JSON but rejects ZIP before proof issuance',
  async (source) => {
    expect(getCredentialFileAccept(source)).toBe('.json,application/json')
    expect(
      getCredentialFileSelectionError(source, [
        { name: 'accounts.json', size: 20 },
      ])
    ).toBeNull()
    expect(
      getCredentialFileSelectionError(source, [
        { name: 'accounts.zip', size: 20 },
      ])
    ).toBe('This file type is not supported for the selected source.')
    const { post } = mockTransport()
    renderDialog('import')
    const user = await selectImport(source, [credentialFile('accounts.zip')])
    expect(screen.getByRole('alert')).toHaveTextContent(
      'This file type is not supported for the selected source.'
    )
    expect(screen.getByLabelText('Credential files')).toHaveAttribute(
      'aria-invalid',
      'true'
    )
    expect(
      screen.getByRole('button', { name: 'Import credential files' })
    ).toBeDisabled()
    await user.click(
      screen.getByRole('button', { name: 'Import credential files' })
    )
    expect(post).not.toHaveBeenCalled()
  }
)

test.each(['cliproxy-auth-files', 'codearts2api', 'codebuddy2api'] as const)(
  '%s retains explicitly supported ZIP uploads',
  (source) => {
    expect(getCredentialFileAccept(source)).toContain('.zip')
    expect(
      getCredentialFileSelectionError(source, [
        { name: 'credentials.zip', size: 20 },
      ])
    ).toBeNull()
  }
)

test('Platform2API snapshots are unavailable without hiding the unsupported source', () => {
  const { post } = mockTransport()
  renderDialog('import')
  const option = screen.getByRole('option', {
    name: 'Platform2API snapshot (Not supported yet)',
  })
  expect(option).toBeDisabled()
  expect(
    ACCOUNT_CREDENTIAL_SOURCE_OPTIONS.find(
      (source) => source.value === 'platform2api-snapshot'
    )?.unavailable
  ).toBe(true)
  expect(
    getCredentialFileSelectionError('platform2api-snapshot', [
      { name: 'accounts.json', size: 20 },
    ])
  ).toBe(
    'Platform2API snapshots are not portable credentials and cannot be imported.'
  )
  expect(post).not.toHaveBeenCalled()
})

test('file limits reject empty, oversized and over-count selections with source-specific extensions', () => {
  expect(getCredentialFileSelectionError('cliproxy-auth-files', [])).toBe(
    'Select 1 to 100 files.'
  )
  expect(
    getCredentialFileSelectionError(
      'cliproxy-auth-files',
      Array.from({ length: 101 }, () => ({ name: 'account.json', size: 1 }))
    )
  ).toBe('Select 1 to 100 files.')
  expect(
    getCredentialFileSelectionError('native-account-json', [
      { name: 'a.json', size: 1 },
      { name: 'b.json', size: 1 },
    ])
  ).toBe('Select a single file for this source.')
  expect(
    getCredentialFileSelectionError('codebuddy2api', [
      { name: 'account.json', size: 20 },
    ])
  ).toBe('This file type is not supported for the selected source.')
  expect(
    getCredentialFileSelectionError('codearts2api', [
      { name: 'account.json', size: 20 },
    ])
  ).toBe('This file type is not supported for the selected source.')
  expect(
    getCredentialFileSelectionError('cliproxy-auth-files', [
      { name: 'empty.json', size: 0 },
    ])
  ).toBe('A credential file must be 1 MiB or smaller.')
  expect(
    getCredentialFileSelectionError('cliproxy-auth-files', [
      { name: 'large.json', size: (1 << 20) + 1 },
    ])
  ).toBe('A credential file must be 1 MiB or smaller.')
  expect(
    getCredentialFileSelectionError('cliproxy-auth-files', [
      { name: 'large.zip', size: (16 << 20) + 1 },
    ])
  ).toBe('A ZIP archive must be 16 MiB or smaller.')
  expect(
    getCredentialFileSelectionError(
      'cliproxy-auth-files',
      Array.from({ length: 3 }, () => ({
        name: 'accounts.zip',
        size: 11 << 20,
      }))
    )
  ).toBe('The selected files exceed the 32 MiB upload limit.')
})

test('a source switch clears the selected File objects and native input', async () => {
  mockTransport()
  renderDialog('import')
  const user = await selectImport()
  await user.selectOptions(
    screen.getByRole('combobox', { name: 'Import source' }),
    'zcode2api'
  )
  expect(screen.getByLabelText('Credential files')).toHaveValue('')
  expect(
    screen.getByRole('button', { name: 'Import credential files' })
  ).toBeDisabled()
  expect(screen.queryByText('1 files selected')).not.toBeInTheDocument()
})

test('Sub2API validates syntax on submit then preserves raw JSON without requiring step-up verification', async () => {
  const { post } = mockTransport()
  renderDialog('import')
  const user = userEvent.setup()
  const invalid = new File(['malformed'], 'malformed.json', {
    type: 'application/json',
  })
  Object.defineProperty(invalid, 'text', { value: async () => 'malformed' })
  await user.upload(screen.getByLabelText('sub2api JSON file'), invalid)
  await user.click(screen.getByRole('button', { name: /^Import$/ }))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Invalid sub2api account file'
  )
  expect(post).not.toHaveBeenCalled()
  const raw =
    '{"type":"sub2api-data","version":1,"accounts":[{"large":9007199254740993}],"proxies":[]}'
  const valid = new File([raw], 'backup.json', { type: 'application/json' })
  Object.defineProperty(valid, 'text', { value: async () => raw })
  await user.upload(screen.getByLabelText('sub2api JSON file'), valid)
  await user.click(screen.getByRole('button', { name: /^Import$/ }))
  await waitFor(() =>
    expect(screen.getByRole('status')).toHaveTextContent(
      'Imported 1 accounts; 0 failed'
    )
  )
  expect(post.mock.calls.filter(([url]) => url === '/api/verify')).toHaveLength(
    0
  )
  expect(
    post.mock.calls.find(([url]) => url === '/api/account/import')?.[1]
  ).toBe(raw)
})

test('multiple credential files use repeated multipart parts without step-up verification or Query cache', async () => {
  const { post } = mockTransport()
  const { client } = renderDialog('import')
  const files = [
    credentialFile('private-one.json'),
    credentialFile('private-two.json'),
  ]
  const user = await selectImport('cliproxy-auth-files', files)
  await user.click(
    screen.getByRole('button', { name: 'Import credential files' })
  )
  await waitFor(() =>
    expect(screen.getByRole('status')).toHaveTextContent(
      'Imported 1 credentials; 0 failed'
    )
  )
  expect(credentialImportOperation()).toEqual({
    scope: 'admin.account.manage',
    context: { action: 'import-credentials', ids: [] },
  })
  expect(post.mock.calls.filter(([url]) => url === '/api/verify')).toHaveLength(
    0
  )
  const request = post.mock.calls.find(
    ([url]) => url === '/api/account/import/credentials'
  )
  if (!request) throw new Error('Credential import was not dispatched')
  expect((request[1] as FormData).getAll('files')).toEqual(files)
  expect(request[2]).toMatchObject({
    params: { source: 'cliproxy-auth-files' },
  })
  expect(screen.queryByText('private-one.json')).not.toBeInTheDocument()
  expect(screen.queryByText('synthetic-import-access')).not.toBeInTheDocument()
  expect(
    client
      .getMutationCache()
      .getAll()
      .every(
        (mutation) =>
          mutation.state.variables === undefined &&
          mutation.state.data === undefined
      )
  ).toBe(true)
  expect(client.getQueryCache().getAll()).toHaveLength(0)
})

test.each([
  ['native-account-json', 'account.json'],
  ['cnb2api-panel', 'accounts.json'],
  ['codearts2api', 'codearts-account.json'],
  ['codebuddy2api', 'account.info'],
  ['zcode2api', 'accounts.json'],
])(
  '%s submits its accepted file extension with the explicitly selected source',
  async (source, filename) => {
    const { post } = mockTransport()
    renderDialog('import')
    const user = await selectImport(source, [credentialFile(filename)])
    await user.click(
      screen.getByRole('button', { name: 'Import credential files' })
    )
    await waitFor(() =>
      expect(screen.getByRole('status')).toHaveTextContent(
        'Imported 1 credentials; 0 failed'
      )
    )
    const request = post.mock.calls.find(
      ([url]) => url === '/api/account/import/credentials'
    )
    if (!request) throw new Error('Credential import was not dispatched')
    expect(request[2]).toMatchObject({ params: { source } })
    expect(
      (request[1] as FormData)
        .getAll('files')
        .map((file) => (file as File).name)
    ).toEqual([filename])
  }
)

test('credential and legacy partial results display only fixed failure messages, not reflected secrets', () => {
  render(
    <>
      <AccountsImportCredentialResult
        result={{
          created: 1,
          failed: 1,
          items: [
            {
              index: 1,
              source: 'cliproxy-auth-files',
              success: false,
              message: 'token=synthetic-private-token',
            },
          ],
        }}
      />
      <AccountsImportResult
        result={{
          account_created: 1,
          account_failed: 1,
          proxy_created: 0,
          proxy_reused: 0,
          proxy_failed: 0,
          errors: [
            {
              kind: 'account',
              name: 'private-account.json',
              message: 'token=synthetic-private-token',
            },
          ],
        }}
      />
    </>
  )
  expect(screen.getAllByRole('status')[0]).toHaveTextContent(
    'Credential 2: Invalid credential file'
  )
  expect(screen.getAllByRole('status')[1]).toHaveTextContent(
    'Invalid account data'
  )
  expect(
    screen.queryByText(/synthetic-private-token|private-account.json/)
  ).not.toBeInTheDocument()
})

test('gateway-checkin import result shows bound, ambiguous and per-entry reasons', () => {
  render(
    <AccountsImportCredentialResult
      result={{
        created: 2,
        updated: 1,
        failed: 1,
        bound: 3,
        ambiguous: 2,
        items: [],
        errors: [
          {
            index: 1,
            kind: 'account',
            account: 'second@example.com',
            message: 'Invalid account data',
          },
        ],
      }}
    />
  )
  const status = screen.getByRole('status')
  expect(status).toHaveTextContent('Updated 1 existing')
  expect(status).toHaveTextContent('Auto-bound 3 channels')
  expect(status).toHaveTextContent('2 channels need manual selection')
  expect(status).toHaveTextContent('Account 2 (second@example.com)')
  expect(status).toHaveTextContent('Invalid account data')
})

test('cancelling export verification prevents dispatch and requests a fresh proof on retry', async () => {
  const { get } = mockTransport('password')
  renderDialog('export')
  const user = await confirmExport()
  await screen.findByLabelText('Password', { selector: 'input' })
  const verification = screen.getByRole('dialog', {
    name: 'Export credential files',
  })
  await user.click(within(verification).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.getByRole('combobox')).toBeEnabled())
  expect(
    get.mock.calls.filter(([url]) => url === '/api/account/export/credentials')
  ).toHaveLength(0)
  await confirmExport()
  await screen.findByLabelText('Password', { selector: 'input' })
  expect(
    get.mock.calls.filter(([url]) => url === '/api/verify/methods')
  ).toHaveLength(2)
})

test('export proof has empty IDs while the attachment query retains the complete sorted selected set', async () => {
  const { get, post } = mockTransport()
  const { onExported, onOpenChange, client } = renderDialog(
    'export',
    [42, 17, 17]
  )
  await confirmExport()
  await waitFor(() => expect(onExported).toHaveBeenCalledOnce())
  expect(credentialExportOperation()).toEqual({
    scope: 'admin.account.manage',
    context: { action: 'export-credentials', ids: [] },
  })
  expect(
    post.mock.calls.find(([url]) => url === '/api/verify')?.[1]
  ).toMatchObject({ scope: 'admin.account.manage' })
  expect(
    (
      post.mock.calls.find(([url]) => url === '/api/verify')?.[1] as
        | { context: unknown }
        | undefined
    )?.context
  ).toEqual({ action: 'export-credentials', ids: [] })
  const request = get.mock.calls.find(
    ([url]) => url === '/api/account/export/credentials'
  )
  if (!request) throw new Error('Credential export was not dispatched')
  expect(request[1]).toMatchObject({
    params: { source: 'native-account-json', ids: '17,42' },
    responseType: 'blob',
    singleUseAuthorization: true,
    headers: { 'X-Security-Proof': proofToken },
  })
  expect(URL.createObjectURL).toHaveBeenCalledOnce()
  expect(HTMLAnchorElement.prototype.click).toHaveBeenCalledOnce()
  expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:synthetic')
  expect(onOpenChange).toHaveBeenCalledWith(false)
  expect(
    client
      .getMutationCache()
      .getAll()
      .every(
        (mutation) =>
          mutation.state.data === undefined &&
          mutation.state.variables === undefined
      )
  ).toBe(true)
})

test('legacy Sub2API export keeps target-bound proof and its original raw attachment route', async () => {
  const { get, post } = mockTransport()
  renderDialog('export', [42, 17, 17])
  await confirmExport('sub2api-data')
  await waitFor(() =>
    expect(HTMLAnchorElement.prototype.click).toHaveBeenCalledOnce()
  )
  expect(
    post.mock.calls.find(([url]) => url === '/api/verify')?.[1]
  ).toMatchObject({ context: { action: 'export', ids: [17, 42] } })
  expect(
    get.mock.calls.find(([url]) => url === '/api/account/export')?.[1]
  ).toMatchObject({ params: { ids: '17,42' }, singleUseAuthorization: true })
})

test.each([
  'cliproxy-auth-files',
  'cnb2api-panel',
  'codearts2api',
  'codebuddy2api',
  'zcode2api',
] as const)(
  '%s downloads the verified source attachment without changing its bytes',
  async (source) => {
    const { get, post } = mockTransport()
    const view = renderDialog('export', [17])
    await confirmExport(source)
    await waitFor(() => expect(view.onExported).toHaveBeenCalledOnce())
    expect(
      get.mock.calls.find(
        ([url]) => url === '/api/account/export/credentials'
      )?.[1]
    ).toMatchObject({ params: { ids: '17', source } })
    expect(
      (
        post.mock.calls.find(([url]) => url === '/api/verify')?.[1] as
          | { context: unknown }
          | undefined
      )?.context
    ).toEqual({ action: 'export-credentials', ids: [] })
    expect(URL.createObjectURL).toHaveBeenCalledWith(exported.data)
  }
)

test('a failed legacy export returns to the format dialog without downloading its JSON error response', async () => {
  const { get } = mockTransport()
  get.mockImplementation(async (url) => {
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'admin.account.manage',
            methods: [{ method: 'session', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    throw new AxiosError(
      'synthetic-private-token',
      'ERR_BAD_REQUEST',
      undefined,
      undefined,
      {
        status: 500,
        statusText: 'Internal Server Error',
        headers: { 'content-type': 'application/json' },
        config: {} as never,
        data: { message: 'Account storage is unavailable' },
      }
    )
  })
  renderDialog('export')
  await confirmExport('sub2api-data')
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Account storage is unavailable'
  )
  expect(URL.createObjectURL).not.toHaveBeenCalled()
  expect(screen.getByRole('combobox')).toHaveValue('sub2api-data')
})

test('an invalid selected ID rejects the whole export rather than silently dropping a target', async () => {
  const { get } = mockTransport()
  await expect(
    exportCredentialFiles(
      'native-account-json',
      [17, -1],
      proofToken,
      new AbortController().signal
    )
  ).rejects.toThrow('Invalid account data')
  expect(get).not.toHaveBeenCalled()
})

test.each(['import', 'export'] as const)(
  'rapid repeated %s confirmation spends one proof and dispatches once',
  async (kind) => {
    const pending = deferred<{
      data: { success: boolean; data: typeof imported }
    }>()
    const { get, post } = mockTransport()
    if (kind === 'import') {
      post.mockImplementation(async (url) => {
        if (url === '/api/verify') {
          return {
            data: {
              success: true,
              data: {
                proof_token: proofToken,
                scope: 'admin.account.manage',
                method: 'session',
                expires_at: Math.floor(Date.now() / 1000) + 300,
              },
            },
          }
        }
        return pending.promise
      })
    }
    renderDialog(kind)
    if (kind === 'import') {
      await selectImport()
      const submit = screen.getByRole('button', {
        name: 'Import credential files',
      })
      act(() => {
        fireEvent.click(submit)
        fireEvent.click(submit)
      })
      await waitFor(() =>
        expect(
          post.mock.calls.filter(
            ([url]) => url === '/api/account/import/credentials'
          )
        ).toHaveLength(1)
      )
      await act(async () =>
        pending.resolve({ data: { success: true, data: imported } })
      )
    } else {
      const user = userEvent.setup()
      await user.selectOptions(
        screen.getByRole('combobox'),
        'native-account-json'
      )
      await user.click(
        screen.getByRole('button', { name: 'Export credentials' })
      )
      const submit = within(screen.getByRole('alertdialog')).getByRole(
        'button',
        { name: 'Download' }
      )
      act(() => {
        fireEvent.click(submit)
        fireEvent.click(submit)
      })
      await waitFor(() =>
        expect(
          get.mock.calls.filter(
            ([url]) => url === '/api/account/export/credentials'
          )
        ).toHaveLength(1)
      )
    }
    expect(
      post.mock.calls.filter(([url]) => url === '/api/verify')
    ).toHaveLength(kind === 'export' ? 1 : 0)
  }
)

test('failed export returns to the format dialog and a manual retry obtains a new proof', async () => {
  const { get, post } = mockTransport()
  let attempt = 0
  get.mockImplementation(async (url) => {
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'admin.account.manage',
            methods: [{ method: 'session', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    attempt++
    if (attempt === 1) {
      throw new AxiosError(
        'token=synthetic-private-token',
        'ERR_BAD_REQUEST',
        undefined,
        undefined,
        {
          status: 400,
          statusText: 'Bad Request',
          headers: { 'content-type': 'application/json' },
          config: {} as never,
          data: { message: 'Invalid credential file' },
        }
      )
    }
    return exported
  })
  const { onExported } = renderDialog('export')
  await confirmExport('codearts2api')
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Invalid credential file'
  )
  expect(screen.getByRole('combobox')).toHaveValue('codearts2api')
  expect(URL.createObjectURL).not.toHaveBeenCalled()
  expect(onExported).not.toHaveBeenCalled()
  await confirmExport('codearts2api')
  await waitFor(() => expect(onExported).toHaveBeenCalledOnce())
  expect(post.mock.calls.filter(([url]) => url === '/api/verify')).toHaveLength(
    2
  )
  const headers = get.mock.calls
    .filter(([url]) => url === '/api/account/export/credentials')
    .map(([, config]) => config?.headers?.['X-Security-Proof'])
  expect(headers).toEqual([proofToken, `${proofToken}-2`])
})

test('a wrapped unsafe import failure shows a fixed error and preserves files for explicit retry', async () => {
  const { post } = mockTransport()
  post.mockImplementation(async (url) => {
    if (url === '/api/verify') {
      return {
        data: {
          success: true,
          data: {
            proof_token: proofToken,
            scope: 'admin.account.manage',
            method: 'session',
            expires_at: Math.floor(Date.now() / 1000) + 300,
          },
        },
      }
    }
    throw new AxiosError(
      'token=synthetic-private-token',
      'ERR_BAD_REQUEST',
      undefined,
      undefined,
      {
        status: 400,
        statusText: 'Bad Request',
        headers: {},
        config: {} as never,
        data: { message: 'token=synthetic-private-token' },
      }
    )
  })
  renderDialog('import')
  const user = await selectImport()
  await user.click(
    screen.getByRole('button', { name: 'Import credential files' })
  )
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Failed to import account credentials'
  )
  expect(screen.queryByText(/synthetic-private-token/)).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('button', { name: 'Import credential files' })
  )
  await waitFor(() =>
    expect(
      post.mock.calls.filter(
        ([url]) => url === '/api/account/import/credentials'
      )
    ).toHaveLength(2)
  )
})

test.each(['import', 'export'] as const)(
  'closing %s during transport aborts and suppresses late completion',
  async (kind) => {
    const pending = deferred<typeof exported>()
    const { get, post } = mockTransport()
    let signal: AbortSignal | undefined
    if (kind === 'export') {
      get.mockImplementation(async (url, options) => {
        if (url === '/api/verify/methods') {
          return {
            data: {
              success: true,
              data: {
                scope: 'admin.account.manage',
                methods: [{ method: 'session', available: true }],
                oauth_providers: [],
                password_encryption_enabled: false,
              },
            },
          }
        }
        signal = options?.signal as AbortSignal
        return pending.promise
      })
    } else {
      post.mockImplementation(async (url, _body, options) => {
        if (url === '/api/verify') {
          return {
            data: {
              success: true,
              data: {
                proof_token: proofToken,
                scope: 'admin.account.manage',
                method: 'session',
                expires_at: Math.floor(Date.now() / 1000) + 300,
              },
            },
          }
        }
        signal = options?.signal as AbortSignal
        return pending.promise
      })
    }
    const view = renderDialog(kind)
    if (kind === 'import') {
      const user = await selectImport()
      await user.click(
        screen.getByRole('button', { name: 'Import credential files' })
      )
    } else await confirmExport()
    await waitFor(() => expect(signal).toBeDefined())
    await userEvent.setup().click(
      screen.getAllByRole('button', {
        name: kind === 'import' ? 'Close' : 'Cancel',
      })[0]
    )
    expect(signal?.aborted).toBe(true)
    await act(async () => pending.resolve(exported))
    expect(URL.createObjectURL).not.toHaveBeenCalled()
    expect(view.onExported).not.toHaveBeenCalled()
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  }
)

test('changing export targets aborts the old selection and cannot download its late attachment', async () => {
  const pending = deferred<typeof exported>()
  const { get } = mockTransport()
  let signal: AbortSignal | undefined
  get.mockImplementation(async (url, options) => {
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'admin.account.manage',
            methods: [{ method: 'session', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    signal = options?.signal as AbortSignal
    return pending.promise
  })
  const view = renderDialog('export')
  await confirmExport()
  await waitFor(() => expect(signal).toBeDefined())
  view.rerender(view.content(true, [42]))
  expect(signal?.aborted).toBe(true)
  await act(async () => pending.resolve(exported))
  expect(URL.createObjectURL).not.toHaveBeenCalled()
  expect(view.onExported).not.toHaveBeenCalled()
  expect(screen.getByText('Exporting 1 accounts')).toBeVisible()
})

test.each(['import', 'export'] as const)(
  'replacing identity during %s aborts and suppresses a late failure',
  async (kind) => {
    const pending = deferred<typeof exported>()
    const { get, post } = mockTransport()
    let signal: AbortSignal | undefined
    if (kind === 'export') {
      get.mockImplementation(async (url, options) => {
        if (url === '/api/verify/methods') {
          return {
            data: {
              success: true,
              data: {
                scope: 'admin.account.manage',
                methods: [{ method: 'session', available: true }],
                oauth_providers: [],
                password_encryption_enabled: false,
              },
            },
          }
        }
        signal = options?.signal as AbortSignal
        return pending.promise
      })
    } else {
      post.mockImplementation(async (url, _body, options) => {
        if (url === '/api/verify') {
          return {
            data: {
              success: true,
              data: {
                proof_token: proofToken,
                scope: 'admin.account.manage',
                method: 'session',
                expires_at: Math.floor(Date.now() / 1000) + 300,
              },
            },
          }
        }
        signal = options?.signal as AbortSignal
        return pending.promise
      })
    }
    const view = renderDialog(kind)
    const invalidate = vi.spyOn(view.client, 'invalidateQueries')
    if (kind === 'import') {
      const user = await selectImport()
      await user.click(
        screen.getByRole('button', { name: 'Import credential files' })
      )
    } else await confirmExport()
    await waitFor(() => expect(signal).toBeDefined())
    act(() =>
      useAuthStore
        .getState()
        .auth.setUser({ id: 2, username: 'other-root', role: 100 })
    )
    expect(signal?.aborted).toBe(true)
    await act(async () => pending.reject(new Error('synthetic-private-token')))
    expect(URL.createObjectURL).not.toHaveBeenCalled()
    expect(view.onExported).not.toHaveBeenCalled()
    expect(invalidate).not.toHaveBeenCalled()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    if (kind === 'import') {
      expect(screen.getByLabelText('Credential files')).toHaveValue('')
    }
  }
)

test('logout and re-login between renders discard selected import files and allow a fresh verified import for the same root', async () => {
  const { post } = mockTransport()
  renderDialog('import')
  await selectImport()
  act(() => {
    useAuthStore.getState().auth.reset()
    useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  })
  expect(screen.getByLabelText('Credential files')).toHaveValue('')
  expect(
    screen.getByRole('button', { name: 'Import credential files' })
  ).toBeDisabled()
  const user = await selectImport()
  await user.click(
    screen.getByRole('button', { name: 'Import credential files' })
  )
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Imported 1 credentials; 0 failed'
  )
  expect(post.mock.calls.filter(([url]) => url === '/api/verify')).toHaveLength(
    0
  )
  expect(
    post.mock.calls.filter(([url]) => url === '/api/account/import/credentials')
  ).toHaveLength(1)
})

test('safe credential error keys and stable proof codes survive wrappers without exposing an unsafe cause', async () => {
  const t = (key: string) => key
  const safe = new AuthOperationError('Invalid credential file')
  const proof = new AuthOperationError(
    'synthetic-private-token',
    'SECURITY_PROOF_CONSUMED'
  )
  const masked = new AuthOperationError('Please try again later.', undefined, {
    cause: new AxiosError('synthetic-private-token'),
  })
  await expect(getCredentialRequestErrorMessage(safe, t)).resolves.toBe(
    'Invalid credential file'
  )
  await expect(getCredentialRequestErrorMessage(proof, t)).resolves.toBe(
    'This verification has already been used. Please verify again.'
  )
  await expect(getCredentialRequestErrorMessage(masked, t)).resolves.toBeNull()
  await expect(
    getCredentialRequestErrorMessage(
      new AuthOperationError('凭证文件无效'),
      (key) => (key === 'Invalid credential file' ? '凭证文件无效' : key)
    )
  ).resolves.toBe('凭证文件无效')
})

test.each(['viewer', 'role', 'session'] as const)(
  'changing %s during export verification aborts before an attachment request',
  async (change) => {
    const { get, post } = mockTransport('password')
    renderDialog('export')
    await confirmExport()
    await screen.findByLabelText('Password', { selector: 'input' })
    act(() => {
      if (change === 'viewer') {
        useAuthStore
          .getState()
          .auth.setUser({ id: 2, username: 'other-root', role: 100 })
      } else if (change === 'role') {
        useAuthStore
          .getState()
          .auth.setUser({ id: 1, username: 'root', role: 10 })
      } else {
        useAuthStore.setState((state) => ({
          auth: {
            ...state.auth,
            session: {
              sid: 'replacement-session',
              current: true,
              login_method: 'password',
              ip: '',
              user_agent: '',
              created_at: 1,
              last_active_at: 1,
              expires_at: 1900000000,
            },
          },
        }))
      }
    })
    await waitFor(() =>
      expect(
        screen.queryByLabelText('Password', { selector: 'input' })
      ).not.toBeInTheDocument()
    )
    expect(
      post.mock.calls.filter(([url]) => url === '/api/verify')
    ).toHaveLength(0)
    expect(
      get.mock.calls.filter(
        ([url]) => url === '/api/account/export/credentials'
      )
    ).toHaveLength(0)
    expect(URL.createObjectURL).not.toHaveBeenCalled()
  }
)

test('unmounting export while proof methods load aborts verification and ignores a late proof', async () => {
  const methods = deferred<{
    data: {
      success: boolean
      data: {
        scope: string
        methods: { method: string; available: boolean }[]
        oauth_providers: never[]
        password_encryption_enabled: boolean
      }
    }
  }>()
  const { get, post } = mockTransport()
  let signal: AbortSignal | undefined
  get.mockImplementation(async (_url, options) => {
    signal = options?.signal as AbortSignal
    return methods.promise
  })
  const view = renderDialog('export')
  await confirmExport()
  await waitFor(() => expect(signal).toBeDefined())
  view.unmount()
  expect(signal?.aborted).toBe(true)
  await act(async () =>
    methods.resolve({
      data: {
        success: true,
        data: {
          scope: 'admin.account.manage',
          methods: [{ method: 'session', available: true }],
          oauth_providers: [],
          password_encryption_enabled: false,
        },
      },
    })
  )
  expect(post).not.toHaveBeenCalled()
})

test.each(['import', 'export'] as const)(
  'unmounting %s while its HTTP request is pending aborts the request and suppresses late success',
  async (kind) => {
    const importedResponse = { data: { success: true, data: imported } }
    const importPending = deferred<typeof importedResponse>()
    const exportPending = deferred<typeof exported>()
    const { get, post } = mockTransport()
    let signal: AbortSignal | undefined
    if (kind === 'import') {
      post.mockImplementation(async (url, _body, config) => {
        if (url === '/api/verify') {
          return {
            data: {
              success: true,
              data: {
                proof_token: proofToken,
                scope: 'admin.account.manage',
                method: 'session',
                expires_at: Math.floor(Date.now() / 1000) + 300,
              },
            },
          }
        }
        signal = config?.signal as AbortSignal
        return importPending.promise
      })
    } else {
      get.mockImplementation(async (url, config) => {
        if (url === '/api/verify/methods') {
          return {
            data: {
              success: true,
              data: {
                scope: 'admin.account.manage',
                methods: [{ method: 'session', available: true }],
                oauth_providers: [],
                password_encryption_enabled: false,
              },
            },
          }
        }
        signal = config?.signal as AbortSignal
        return exportPending.promise
      })
    }
    const view = renderDialog(kind)
    const invalidate = vi.spyOn(view.client, 'invalidateQueries')
    if (kind === 'import') {
      const user = await selectImport()
      await user.click(
        screen.getByRole('button', { name: 'Import credential files' })
      )
    } else await confirmExport()
    await waitFor(() => expect(signal).toBeDefined())
    view.unmount()
    expect(signal?.aborted).toBe(true)
    await act(async () => {
      importPending.resolve(importedResponse)
      exportPending.resolve(exported)
    })
    expect(invalidate).not.toHaveBeenCalled()
    expect(view.onExported).not.toHaveBeenCalled()
    expect(URL.createObjectURL).not.toHaveBeenCalled()
  }
)

test('an export error body decoded after a session change cannot populate the replacement dialog', async () => {
  const text = deferred<string>()
  const body = new Blob(['{}'], { type: 'application/json' })
  Object.defineProperty(body, 'text', { value: vi.fn(() => text.promise) })
  const { get } = mockTransport()
  get.mockImplementation(async (url) => {
    if (url === '/api/verify/methods') {
      return {
        data: {
          success: true,
          data: {
            scope: 'admin.account.manage',
            methods: [{ method: 'session', available: true }],
            oauth_providers: [],
            password_encryption_enabled: false,
          },
        },
      }
    }
    throw new AxiosError(
      'Request failed',
      'ERR_BAD_REQUEST',
      undefined,
      undefined,
      {
        status: 400,
        statusText: 'Bad Request',
        headers: { 'content-type': 'application/json' },
        config: {} as never,
        data: body,
      }
    )
  })
  renderDialog('export')
  await confirmExport()
  await waitFor(() => expect(body.text).toHaveBeenCalled())
  act(() =>
    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        session: {
          sid: 'replacement-session',
          current: true,
          login_method: 'password',
          ip: '',
          user_agent: '',
          created_at: 1,
          last_active_at: 1,
          expires_at: 1900000000,
        },
      },
    }))
  )
  await act(async () => text.resolve('{"message":"Invalid credential file"}'))
  expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  expect(URL.createObjectURL).not.toHaveBeenCalled()
})

test.each(['expired', 'consumed'] as const)(
  'a source export rejected for an %s proof does not retry or download',
  async (reason) => {
    const { get, post } = mockTransport()
    get.mockImplementation(async (url) => {
      if (url === '/api/verify/methods') {
        return {
          data: {
            success: true,
            data: {
              scope: 'admin.account.manage',
              methods: [{ method: 'session', available: true }],
              oauth_providers: [],
              password_encryption_enabled: false,
            },
          },
        }
      }
      const json = JSON.stringify({
        code:
          reason === 'expired'
            ? 'SECURITY_PROOF_EXPIRED'
            : 'SECURITY_PROOF_CONSUMED',
        message: 'synthetic-private-token',
      })
      const data = new Blob([json], { type: 'application/json' })
      Object.defineProperty(data, 'text', { value: async () => json })
      throw new AxiosError(
        'synthetic-private-token',
        'ERR_BAD_REQUEST',
        undefined,
        undefined,
        {
          status: 403,
          statusText: 'Forbidden',
          headers: { 'content-type': 'application/json' },
          config: {} as never,
          data,
        }
      )
    })
    renderDialog('export')
    await confirmExport()
    const expected =
      reason === 'expired'
        ? 'Security verification has expired. Please verify again.'
        : 'This verification has already been used. Please verify again.'
    expect(await screen.findByRole('alert')).toHaveTextContent(expected)
    expect(
      get.mock.calls.filter(
        ([url]) => url === '/api/account/export/credentials'
      )
    ).toHaveLength(1)
    expect(
      post.mock.calls.filter(([url]) => url === '/api/verify')
    ).toHaveLength(1)
    expect(URL.createObjectURL).not.toHaveBeenCalled()
  }
)

test('an export confirmation is cleared on logout and re-login even when the eventual identity is unchanged', async () => {
  const { get, post } = mockTransport()
  const view = renderDialog('export')
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Export credentials' }))
  expect(screen.getByRole('alertdialog')).toBeVisible()
  act(() => {
    useAuthStore.getState().auth.reset()
    useAuthStore.getState().auth.setUser({ id: 1, username: 'root', role: 100 })
  })
  await waitFor(() =>
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  )
  expect(screen.getByRole('combobox')).toHaveValue('sub2api-data')
  await confirmExport()
  await waitFor(() => expect(view.onExported).toHaveBeenCalledTimes(1))
  expect(post.mock.calls.filter(([url]) => url === '/api/verify')).toHaveLength(
    1
  )
  expect(
    get.mock.calls.filter(([url]) => url === '/api/account/export/credentials')
  ).toHaveLength(1)
  expect(URL.createObjectURL).toHaveBeenCalledTimes(1)
})

test.each(['import', 'export'] as const)(
  'same-root re-login cancels an abandoned %s and allows a new verified attempt',
  async (kind) => {
    const pendingImport = deferred<{
      data: { success: boolean; data: typeof imported }
    }>()
    const pendingExport = deferred<typeof exported>()
    const { get, post } = mockTransport()
    let signal: AbortSignal | undefined
    if (kind === 'import') {
      const transport = post.getMockImplementation()
      if (!transport) throw new Error('Missing POST transport fixture')
      post.mockImplementation((url, body, options) => {
        if (url === '/api/account/import/credentials' && !signal) {
          signal = options?.signal as AbortSignal
          return pendingImport.promise
        }
        return transport(url, body, options)
      })
    } else {
      const transport = get.getMockImplementation()
      if (!transport) throw new Error('Missing GET transport fixture')
      get.mockImplementation((url, options) => {
        if (url === '/api/account/export/credentials' && !signal) {
          signal = options?.signal as AbortSignal
          return pendingExport.promise
        }
        return transport(url, options)
      })
    }
    const view = renderDialog(kind)
    const invalidate = vi.spyOn(view.client, 'invalidateQueries')
    if (kind === 'import') {
      const user = await selectImport()
      await user.click(
        screen.getByRole('button', { name: 'Import credential files' })
      )
    } else await confirmExport()
    await waitFor(() => expect(signal).toBeDefined())
    act(() => {
      useAuthStore.getState().auth.reset()
      useAuthStore
        .getState()
        .auth.setUser({ id: 1, username: 'root', role: 100 })
    })
    expect(signal?.aborted).toBe(true)
    await act(async () => {
      pendingImport.resolve({ data: { success: true, data: imported } })
      pendingExport.resolve(exported)
    })
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    expect(invalidate).not.toHaveBeenCalled()
    expect(URL.createObjectURL).not.toHaveBeenCalled()
    expect(view.onExported).not.toHaveBeenCalled()
    if (kind === 'import') {
      const user = await selectImport()
      await user.click(
        screen.getByRole('button', { name: 'Import credential files' })
      )
      expect(await screen.findByRole('status')).toHaveTextContent(
        'Imported 1 credentials; 0 failed'
      )
      expect(invalidate).toHaveBeenCalledTimes(1)
    } else {
      await confirmExport()
      await waitFor(() => expect(view.onExported).toHaveBeenCalledTimes(1))
      expect(URL.createObjectURL).toHaveBeenCalledTimes(1)
    }
    expect(
      post.mock.calls.filter(([url]) => url === '/api/verify')
    ).toHaveLength(kind === 'export' ? 2 : 0)
  }
)

test.each([200, 401])(
  'real credential upload transport keeps multipart files and bearer session after HTTP %s',
  async (status) => {
    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        accessToken: 'synthetic-access',
        accessExpiresAt: Math.floor(Date.now() / 1000) + 600,
      },
    }))
    const files = [credentialFile('first.json'), credentialFile('second.json')]
    const adapter = vi.fn<AxiosAdapter>(async (config) => {
      expect(config.url).toBe('/api/account/import/credentials')
      expect(config.data).toBeInstanceOf(FormData)
      expect((config.data as FormData).getAll('files')).toEqual(files)
      expect(config.headers.getContentType()).toBe(false)
      expect(config.headers.get('X-Security-Proof')).toBeUndefined()
      expect(config.headers.get('Authorization')).toBe(
        'Bearer synthetic-access'
      )
      expect(config.params).toEqual({ source: 'cliproxy-auth-files' })
      if (status === 401) {
        throw new AxiosError(
          'Unauthorized',
          'ERR_BAD_REQUEST',
          config,
          undefined,
          {
            status,
            statusText: 'Unauthorized',
            config,
            headers: {},
            data: { code: 'AUTH_SESSION_REVOKED' },
          }
        )
      }
      return {
        status,
        statusText: 'OK',
        config,
        headers: {},
        data: { success: true, data: imported },
      }
    })
    api.defaults.adapter = adapter
    const result = importCredentialFiles(
      'cliproxy-auth-files',
      files,
      new AbortController().signal
    )
    if (status === 401) {
      await expect(result).rejects.toMatchObject({
        code: 'AUTH_SESSION_REVOKED',
      })
    } else await expect(result).resolves.toEqual(imported)
    expect(adapter).toHaveBeenCalledTimes(1)
  }
)

test('real Sub2API import transport preserves raw JSON and its JSON content type', async () => {
  useAuthStore.setState((state) => ({
    auth: {
      ...state.auth,
      accessToken: 'synthetic-access',
      accessExpiresAt: Math.floor(Date.now() / 1000) + 600,
    },
  }))
  const raw =
    '{"type":"sub2api-data","version":1,"accounts":[{"large":9007199254740993}],"proxies":[]}'
  const result = {
    proxy_created: 0,
    proxy_reused: 0,
    proxy_failed: 0,
    account_created: 1,
    account_failed: 0,
  }
  const adapter = vi.fn<AxiosAdapter>(async (config) => {
    expect(config.url).toBe('/api/account/import')
    expect(config.data).toBe(raw)
    expect(config.headers.getContentType()).toBe('application/json')
    expect(config.headers.get('X-Security-Proof')).toBeUndefined()
    return {
      status: 200,
      statusText: 'OK',
      config,
      headers: {},
      data: { success: true, data: result },
    }
  })
  api.defaults.adapter = adapter
  await expect(
    importAccounts(raw, new AbortController().signal)
  ).resolves.toEqual(result)
  expect(adapter).toHaveBeenCalledTimes(1)
})

test('download filenames reject traversal, header injection and mismatched source extensions', () => {
  expect(
    getCredentialExportFilename(
      'codearts2api',
      1,
      'attachment; filename="codearts-41.json"'
    )
  ).toBe('codearts-41.json')
  expect(
    getCredentialExportFilename(
      'codearts2api',
      1,
      'attachment; filename="account.json"'
    )
  ).toBe('codearts-account.json')
  expect(
    getCredentialExportFilename(
      'codebuddy2api',
      3,
      'attachment; filename="../../token.info"'
    )
  ).toBe('credentials.zip')
  expect(
    getCredentialExportFilename(
      'zcode2api',
      1,
      'attachment; filename="accounts.json"'
    )
  ).toBe('accounts.json')
  expect(
    getCredentialExportFilename(
      'cliproxy-auth-files',
      2,
      'attachment; filename="bad\r\nSet-Cookie: secret.zip"'
    )
  ).toBe('credentials.zip')
})
