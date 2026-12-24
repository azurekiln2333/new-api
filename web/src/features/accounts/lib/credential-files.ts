import axios from 'axios'

import type { VerificationOperation } from '@/features/auth/secure-verification/types'
import { api } from '@/lib/api'
import { downloadBlob } from '@/lib/download'
import { authRequestOptions, authResult } from '@/lib/secure-verification'
import {
  getServerErrorMessageKey,
  getServerErrorSources,
  safeServerErrorMessage,
} from '@/lib/server-error-message'

export const PLATFORM2API_SNAPSHOT_SOURCE = 'platform2api-snapshot'
export const SUB2API_DATA_SOURCE = 'sub2api-data'

export const ACCOUNT_CREDENTIAL_IMPORT_SOURCES = [
  'native-account-json',
  'cliproxy-auth-files',
  'cnb2api-panel',
  'codearts2api',
  'codebuddy2api',
  'zcode2api',
  PLATFORM2API_SNAPSHOT_SOURCE,
  'gateway-checkin',
] as const

export const ACCOUNT_CREDENTIAL_EXPORT_SOURCES = [
  'native-account-json',
  'cliproxy-auth-files',
  'cnb2api-panel',
  'codearts2api',
  'codebuddy2api',
  'zcode2api',
  PLATFORM2API_SNAPSHOT_SOURCE,
  'gateway-checkin',
] as const

type CredentialImportSource = (typeof ACCOUNT_CREDENTIAL_IMPORT_SOURCES)[number]
type CredentialExportSource = (typeof ACCOUNT_CREDENTIAL_EXPORT_SOURCES)[number]
type Translate = (key: string, options?: Record<string, unknown>) => string

export interface CredentialImportItem {
  index: number
  source: string
  success: boolean
  account_id?: number
  message?: string
}

export interface CredentialImportResult {
  created: number
  updated?: number
  failed: number
  /** Channels bound automatically to a unique matching site account. */
  bound?: number
  /** Channels with several matching accounts that need manual selection. */
  ambiguous?: number
  items: CredentialImportItem[]
  errors?: { index: number; account?: string; kind: string; message: string }[]
}

export interface CredentialFileResponse {
  blob: Blob
  filename: string
}

export interface CredentialSourceOption {
  value: CredentialImportSource | typeof SUB2API_DATA_SOURCE
  label: string
  accept?: string
  maxFiles: number
  unavailable?: boolean
}

export const ACCOUNT_CREDENTIAL_SOURCE_OPTIONS: readonly CredentialSourceOption[] =
  [
    {
      value: SUB2API_DATA_SOURCE,
      label: 'Sub2API data bundle',
      accept: '.json,application/json',
      maxFiles: 1,
    },
    {
      value: 'native-account-json',
      label: 'Native account JSON',
      accept: '.json,application/json',
      maxFiles: 1,
    },
    {
      value: 'cliproxy-auth-files',
      label: 'CLIProxyAPI auth files',
      accept: '.json,.zip,application/json,application/zip',
      maxFiles: 100,
    },
    {
      value: 'cnb2api-panel',
      label: 'CNB account files',
      accept: '.json,application/json',
      maxFiles: 100,
    },
    {
      value: 'codearts2api',
      label: 'CodeArts credentials',
      accept: '.json,.zip,application/json,application/zip',
      maxFiles: 100,
    },
    {
      value: 'codebuddy2api',
      label: 'CodeBuddy and WorkBuddy credentials',
      accept: '.info,.zip,application/json,application/zip',
      maxFiles: 100,
    },
    {
      value: 'zcode2api',
      label: 'ZCode credentials',
      accept: '.json,application/json',
      maxFiles: 100,
    },
    {
      value: PLATFORM2API_SNAPSHOT_SOURCE,
      label: 'Platform2API snapshot',
      accept: '.json,application/json',
      maxFiles: 100,
      unavailable: true,
    },
    {
      value: 'gateway-checkin',
      label: 'Check-in tool export (gateway-checkin)',
      accept: '.json,application/json',
      maxFiles: 1,
    },
  ]

export const ACCOUNT_CREDENTIAL_EXPORT_OPTIONS: readonly {
  value: CredentialExportSource | typeof SUB2API_DATA_SOURCE
  label: string
}[] = [
  { value: SUB2API_DATA_SOURCE, label: 'Sub2API data bundle' },
  { value: 'native-account-json', label: 'Native account JSON' },
  { value: 'cliproxy-auth-files', label: 'CLIProxyAPI auth files' },
  { value: 'cnb2api-panel', label: 'CNB account files' },
  { value: 'codearts2api', label: 'CodeArts credentials' },
  { value: 'codebuddy2api', label: 'CodeBuddy and WorkBuddy credentials' },
  { value: 'zcode2api', label: 'ZCode credentials' },
]

const FILE_LIMIT = 1 << 20
const ZIP_LIMIT = 16 << 20
// Multipart framing is checked by the server's whole-request limit. Do not
// reject otherwise valid selections by inventing a smaller file-byte budget.
const REQUEST_FILE_BUDGET = 32 << 20
const MAX_PARTS = 100

function expectedExtensions(source: CredentialImportSource): readonly string[] {
  if (source === 'codebuddy2api') return ['.info', '.zip']
  if (source === 'cliproxy-auth-files' || source === 'codearts2api') {
    return ['.json', '.zip']
  }
  return ['.json']
}

export function getCredentialFileAccept(
  source: CredentialImportSource
): string {
  return (
    ACCOUNT_CREDENTIAL_SOURCE_OPTIONS.find((option) => option.value === source)
      ?.accept ?? ''
  )
}

export function getCredentialFileSelectionError(
  source: CredentialImportSource,
  files: readonly Pick<File, 'name' | 'size'>[]
): string | null {
  if (source === PLATFORM2API_SNAPSHOT_SOURCE) {
    return 'Platform2API snapshots are not portable credentials and cannot be imported.'
  }
  if (source === 'native-account-json' && files.length > 1) {
    return 'Select a single file for this source.'
  }
  if (source === 'gateway-checkin' && files.length > 1) {
    return 'Select a single file for this source.'
  }
  if (files.length === 0 || files.length > MAX_PARTS) {
    return 'Select 1 to 100 files.'
  }
  let totalBytes = 0
  for (const file of files) {
    const extension = file.name.slice(file.name.lastIndexOf('.')).toLowerCase()
    if (!expectedExtensions(source).includes(extension)) {
      return 'This file type is not supported for the selected source.'
    }
    if (extension === '.zip') {
      if (file.size === 0 || file.size > ZIP_LIMIT) {
        return 'A ZIP archive must be 16 MiB or smaller.'
      }
    } else if (file.size === 0 || file.size > FILE_LIMIT) {
      return 'A credential file must be 1 MiB or smaller.'
    }
    if (
      source === 'codearts2api' &&
      extension === '.json' &&
      !/^codearts-.+\.json$/.test(file.name)
    ) {
      return 'This file type is not supported for the selected source.'
    }
    totalBytes += file.size
    if (totalBytes > REQUEST_FILE_BUDGET) {
      return 'The selected files exceed the 32 MiB upload limit.'
    }
  }
  return null
}

function safeFilename(value: string): boolean {
  return (
    value.length > 0 &&
    value.length <= 200 &&
    /^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(value) &&
    value !== '.' &&
    value !== '..'
  )
}

function suggestedCredentialFilename(
  source: CredentialExportSource,
  count: number
): string {
  if (source === 'cnb2api-panel' || source === 'zcode2api') {
    return 'accounts.json'
  }
  if (count > 1) return 'credentials.zip'
  if (source === 'codebuddy2api') return 'account.info'
  if (source === 'codearts2api') return 'codearts-account.json'
  return 'account.json'
}

export function getCredentialExportFilename(
  source: CredentialExportSource,
  count: number,
  contentDisposition?: string
): string {
  const match = contentDisposition?.match(
    /(?:^|;)\s*filename\s*=\s*(?:"([^"]*)"|([^;\s]*))/i
  )
  const candidate = match?.[1] ?? match?.[2]
  if (!candidate || !safeFilename(candidate)) {
    return suggestedCredentialFilename(source, count)
  }
  if (source === 'cnb2api-panel' || source === 'zcode2api') {
    return candidate === 'accounts.json'
      ? candidate
      : suggestedCredentialFilename(source, count)
  }
  if (count > 1) {
    return candidate.toLowerCase().endsWith('.zip')
      ? candidate
      : suggestedCredentialFilename(source, count)
  }
  if (source === 'codebuddy2api') {
    return candidate.toLowerCase().endsWith('.info')
      ? candidate
      : suggestedCredentialFilename(source, count)
  }
  if (source === 'codearts2api') {
    return /^codearts-.+\.json$/.test(candidate)
      ? candidate
      : suggestedCredentialFilename(source, count)
  }
  return candidate.toLowerCase().endsWith('.json')
    ? candidate
    : suggestedCredentialFilename(source, count)
}

export function describeCredentialSource(source: string, t: Translate): string {
  switch (source) {
    case SUB2API_DATA_SOURCE:
      return t(
        'Import the existing Sub2API bundle without changing its format.'
      )
    case 'native-account-json':
      return t('Import one new-api AccountInput JSON object.')
    case 'cliproxy-auth-files':
      return t(
        'Import CLIProxyAPI credential JSON files offline; no CPA connection is used.'
      )
    case 'cnb2api-panel':
      return t(
        'Import CNB organization credential records. Workspace registration is not started.'
      )
    case 'codearts2api':
      return t(
        'Import CodeArts credential JSON files without refreshing tokens.'
      )
    case 'codebuddy2api':
      return t('Import CodeBuddy or WorkBuddy .info credential files.')
    case 'zcode2api':
      return t('Import ZCode account JSON objects or accounts.json arrays.')
    case PLATFORM2API_SNAPSHOT_SOURCE:
      return t('Platform2API exposes no portable credential snapshot format.')
    case 'gateway-checkin':
      return t(
        'Import accounts exported by the Gateway Check-In tool. Site types map to Sub2API or New API platforms.'
      )
    default:
      return ''
  }
}

export function credentialImportOperation(): VerificationOperation {
  return {
    scope: 'admin.account.manage',
    context: { action: 'import-credentials', ids: [] },
  }
}

export function credentialExportOperation(): VerificationOperation {
  // Frozen v3: provider-file proofs bind the session and action only. The
  // selected IDs are validated separately in the attachment query.
  return {
    scope: 'admin.account.manage',
    context: { action: 'export-credentials', ids: [] },
  }
}

export async function importCredentialFiles(
  source: CredentialImportSource,
  files: readonly File[],
  signal?: AbortSignal
): Promise<CredentialImportResult> {
  const validation = getCredentialFileSelectionError(source, files)
  if (validation) throw new Error(validation)
  const data = new FormData()
  for (const file of files) data.append('files', file, file.name)
  return authResult<CredentialImportResult>(
    api.post('/api/account/import/credentials', data, {
      ...authRequestOptions,
      params: { source },
      signal,
      skipAuthRefresh: true,
      // Fresh authentication headers default to JSON. Keep these File objects as
      // multipart and let the browser generate its matching boundary.
      transformRequest: [
        (body: FormData, headers) => {
          headers.setContentType(false)
          return body
        },
      ],
    })
  )
}

export async function exportCredentialFiles(
  source: CredentialExportSource,
  ids: readonly number[],
  proof: string,
  signal: AbortSignal
): Promise<CredentialFileResponse> {
  if (ids.length === 0) throw new Error('No account IDs selected.')
  if (
    ids.length > 1000 ||
    ids.some((id) => !Number.isSafeInteger(id) || id <= 0)
  ) {
    throw new Error('Invalid account data')
  }
  const normalizedIds = [...new Set(ids)].sort((left, right) => left - right)
  const response = await api.get<Blob>('/api/account/export/credentials', {
    ...authRequestOptions,
    params: { ids: normalizedIds.join(','), source },
    headers: { 'X-Security-Proof': proof },
    responseType: 'blob',
    singleUseAuthorization: true,
    signal,
  })
  return {
    blob: response.data,
    filename: getCredentialExportFilename(
      source,
      normalizedIds.length,
      response.headers['content-disposition']
    ),
  }
}

const SAFE_CREDENTIAL_ERRORS = new Set([
  'Account changed; reload and try again',
  'Account was not found',
  'Invalid account data',
  'Account storage is unavailable',
  'Invalid sub2api account file',
  'Invalid credential file',
  'Account import source is not implemented',
  'Account proxy reference was not found',
  'Invalid proxy data',
  'Set CRYPTO_SECRET or SESSION_SECRET before storing account credentials',
  'Stored secret could not be opened',
  'Unauthorized, insufficient privileges',
  'Invalid check-in export file',
  'Check-in export has no accounts',
  'Invalid gateway-checkin export file',
])

const GATEWAY_CHECKIN_ERROR_PREFIX = 'Invalid gateway-checkin export file: '

/**
 * The gateway-checkin validator returns `Invalid gateway-checkin export file:
 * <reason>`; the reason names only an entry and field, so it is shown after
 * the translated sentence instead of being dropped to a generic failure.
 */
export function splitGatewayCheckinError(message: string): {
  key: string
  reason: string
} | null {
  if (!message.startsWith(GATEWAY_CHECKIN_ERROR_PREFIX)) return null
  let reason = ''
  for (const character of message.slice(GATEWAY_CHECKIN_ERROR_PREFIX.length)) {
    const code = character.charCodeAt(0)
    // Replace control characters with a space so a crafted reason cannot
    // break the single-line result shown under the translated sentence.
    if (code < 32 || code === 127) {
      reason += ' '
      continue
    }
    reason += character
  }
  reason = reason.trim()
  if (!reason || reason.length > 300) return null
  return { key: 'Invalid gateway-checkin export file', reason }
}

export function formatGatewayCheckinError(
  message: string,
  t: Translate
): string | null {
  const parsed = splitGatewayCheckinError(message)
  if (!parsed) return null
  return `${t(parsed.key)}: ${parsed.reason}`
}

export async function getCredentialRequestErrorMessage(
  error: unknown,
  t: Translate
): Promise<string | null> {
  const codeKey = getServerErrorMessageKey(error)
  if (codeKey) return t(codeKey)
  for (const source of getServerErrorSources(error)) {
    // AuthOperationError is a presentation boundary. Do not unwrap its cause
    // to display text that authentication deliberately concealed.
    if (source[safeServerErrorMessage]) {
      if (typeof source.message !== 'string') return null
      const checkin = formatGatewayCheckinError(source.message, t)
      if (checkin) return checkin
      for (const key of SAFE_CREDENTIAL_ERRORS) {
        if (source.message === key || source.message === t(key)) return t(key)
      }
      return null
    }
    if (!axios.isAxiosError(source) || !source.response) continue
    const response = source.response
    let payload: unknown = response.data
    if (payload instanceof Blob) {
      if (payload.size > 64 * 1024) return null
      const contentType = String(
        response.headers['content-type'] ?? payload.type
      )
      if (!contentType.toLowerCase().includes('json')) return null
      try {
        payload = JSON.parse(await payload.text())
      } catch {
        return null
      }
    }
    const payloadKey = getServerErrorMessageKey(payload)
    if (payloadKey) return t(payloadKey)
    if (!payload || typeof payload !== 'object') return null
    let candidate: string | undefined
    if ('message_key' in payload && typeof payload.message_key === 'string') {
      candidate = payload.message_key
    } else if ('message' in payload && typeof payload.message === 'string') {
      candidate = payload.message
    }
    if (candidate) {
      const checkin = formatGatewayCheckinError(candidate, t)
      if (checkin) return checkin
    }
    if (candidate && SAFE_CREDENTIAL_ERRORS.has(candidate)) return t(candidate)
  }
  return null
}

export function getCredentialImportItemMessage(
  message: string | undefined,
  t: Translate,
  fallback = 'Invalid credential file'
): string {
  if (message) {
    const checkin = formatGatewayCheckinError(message, t)
    if (checkin) return checkin
  }
  return t(message && SAFE_CREDENTIAL_ERRORS.has(message) ? message : fallback)
}

export function localizeCredentialFileError(
  error: unknown,
  t: Translate
): string | null {
  if (!(error instanceof Error)) return null
  const localMessages = new Set([
    'Platform2API snapshots are not portable credentials and cannot be imported.',
    'Select 1 to 100 files.',
    'This file type is not supported for the selected source.',
    'Select a single file for this source.',
    'A ZIP archive must be 16 MiB or smaller.',
    'A credential file must be 1 MiB or smaller.',
    'The selected files exceed the 32 MiB upload limit.',
    'No account IDs selected.',
    'Invalid account data',
    'Invalid sub2api account file',
    'Select a sub2api JSON file up to 16 MB',
    'Select a single file for this source.',
  ])
  return localMessages.has(error.message) ? t(error.message) : null
}

export function downloadCredentialFile(file: CredentialFileResponse): void {
  downloadBlob(file.filename, file.blob)
}

export type { CredentialExportSource, CredentialImportSource }
