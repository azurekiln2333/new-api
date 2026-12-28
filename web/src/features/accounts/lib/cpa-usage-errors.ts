import { AuthOperationError } from '@/lib/secure-verification'

import { cpaErrorMessageKey } from '../components/cpa-source-utils'
import { cpaSourceStopCode } from './cpa-usage'

export interface CpaRefreshFailure {
  sourceStopCode: string | null
  messageKey: string
}

/**
 * Classifies one failed CPA usage refresh. `cpaSourceStopCode` codes stop the
 * whole source; every other code is credential-level and keeps the source
 * usable. The message key always comes from `cpaErrorMessageKey`.
 */
export function cpaRefreshFailure(failure: unknown): CpaRefreshFailure {
  const parsed =
    failure !== null && typeof failure === 'object'
      ? (failure as { code?: string; error_class?: string })
      : {}
  const code =
    parsed.code ||
    parsed.error_class ||
    AuthOperationError.from(failure).code ||
    ''
  return {
    sourceStopCode: code && cpaSourceStopCode(code) ? code : null,
    messageKey: cpaErrorMessageKey(code),
  }
}
