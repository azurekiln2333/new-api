export function cpaErrorMessageKey(code?: string): string {
  switch (code) {
    case 'CPA_AUTH_FAILED':
      return 'CPA rejected the management key'
    case 'CPA_OUTCOME_UNKNOWN':
      return 'CPA request outcome is unknown. Test the connection to resume.'
    case 'CPA_SETTINGS_INVALID':
      return 'Invalid parameters'
    case 'CPA_TIMEOUT':
    case 'timeout':
      return 'Request timed out. Try again later.'
    case 'CPA_CANCELED':
    case 'canceled':
      return 'Refresh canceled'
    case 'CPA_RATE_LIMITED':
    case 'rate_limit':
      return 'Too many requests'
    case 'CPA_INVALID_RESPONSE':
    case 'response':
      return 'Invalid response'
    case 'CPA_CREDENTIAL_NOT_FOUND':
    case 'not_found':
      return 'Content not found.'
    case 'CPA_CREDENTIAL_AUTH_FAILED':
    case 'credential_auth':
    case 'auth':
      return 'CPA rejected the credential. Update the credential and try again.'
    case 'CPA_BUSY':
      return 'Please try again later.'
    default:
      return 'Failed to load CPA credentials'
  }
}

export function normalizeCpaBaseUrl(value: string): string {
  const trimmed = value.trim()
  if (!trimmed || trimmed.includes('://')) return trimmed
  return `https://${trimmed}`
}

export function isValidCpaBaseUrl(value: string): boolean {
  const trimmed = normalizeCpaBaseUrl(value)
  if (!trimmed || trimmed.length > 2048) return false
  try {
    const url = new URL(trimmed)
    const local = ['localhost', '127.0.0.1', '[::1]'].includes(url.hostname)
    const unsafeCharacter = [...trimmed].some(
      (character) =>
        character === '\\' ||
        character.charCodeAt(0) < 32 ||
        character.charCodeAt(0) === 127
    )
    return (
      (url.protocol === 'https:' || (local && url.protocol === 'http:')) &&
      !url.username &&
      !url.password &&
      !url.search &&
      !url.hash &&
      !unsafeCharacter
    )
  } catch {
    return false
  }
}
