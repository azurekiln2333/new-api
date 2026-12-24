/** Site-address matching shared by the channel check-in panel and accounts. */

/** Normalize a site root for exact site-address matching. */
export function canonicalCheckinSiteUrl(raw: unknown): string {
  if (typeof raw !== 'string') return ''
  const trimmed = raw.trim()
  if (!trimmed) return ''
  try {
    const url = new URL(trimmed)
    url.hash = ''
    url.search = ''
    const path = url.pathname.replace(/\/+$/, '').replaceAll(/\/{2,}/g, '/')
    url.pathname = path
    return url.toString().replace(/\/$/, '')
  } catch {
    return trimmed.replace(/\/+$/, '')
  }
}

/** The account record's persisted site root, or undefined when absent. */
export function accountSiteUrl(record: {
  site_url?: string
  credentials_masked?: Record<string, unknown>
}): string | undefined {
  if (typeof record.site_url === 'string' && record.site_url.trim()) {
    return record.site_url.trim()
  }
  const masked = record.credentials_masked ?? {}
  for (const key of ['site_url', 'siteUrl', 'base_url', 'baseUrl']) {
    const value = masked[key]
    if (typeof value === 'string' && value.trim()) return value.trim()
  }
  return undefined
}

export function accountsMatchingSite<
  T extends {
    site_url?: string
    credentials_masked?: Record<string, unknown>
  },
>(records: readonly T[], siteUrl: string | undefined): T[] {
  const canonical = canonicalCheckinSiteUrl(siteUrl)
  if (!canonical) return []
  return records.filter((record) => {
    const recordSite = accountSiteUrl(record)
    return recordSite
      ? canonicalCheckinSiteUrl(recordSite) === canonical
      : false
  })
}
