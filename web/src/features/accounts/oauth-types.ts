export type AccountOAuthProvider = 'anthropic' | 'openai'
export type AccountOAuthMethod = 'pkce' | 'setup-token'

export interface AccountOAuthStart {
  provider: AccountOAuthProvider
  method: AccountOAuthMethod
  name?: string
  notes?: string
}

export type AccountOAuthCompletion =
  | { callback_url: string }
  | { code: string; state: string }

interface AccountOAuthFlowBase {
  flow_id: string
  provider: AccountOAuthProvider
  method: AccountOAuthMethod
  expires_at: number
  poll_after_ms: number
}

export type AccountOAuthFlow = AccountOAuthFlowBase &
  (
    | {
        status: 'awaiting_authorization'
        authorization_url: string
        completion_kind: 'callback_url'
      }
    | { status: 'processing' }
    | {
        status: 'succeeded'
        account_id: number
        platform: string
        type: 'oauth' | 'setup-token'
        name: string
      }
    | { status: 'failed'; failure_code: string }
    | { status: 'expired' }
  )
