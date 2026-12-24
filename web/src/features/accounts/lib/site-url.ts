/** Site-address matching shared by the channel check-in panel and accounts. */

/**
 * The site root behind a channel or account address: no trailing slash and no
 * API suffix, matching the server's rule for automatic binding.
 */
export function canonicalCheckinSiteUrl(raw: unknown): string {
  if (typeof raw !== 'string') return ''
  const trimmed = raw.trim()
  if (!trimmed) return ''
  try {
    const url = new URL(trimmed)
    url.hash = ''
    url.search = ''
    url.pathname = url.pathname
      .replaceAll(/\/{2,}/g, '/')
      .replace(/\/+$/, '')
      .replace(/(\/api\/v1|\/api|\/v1)$/i, '')
    return url.toString().replace(/\/$/, '')
  } catch {
    return trimmed.replace(/\/+$/, '')
  }
}

export function accountsMatchingSite<
  T extends { site_account?: { site_url?: string } },
>(records: readonly T[], siteUrl: string | undefined): T[] {
  const canonical = canonicalCheckinSiteUrl(siteUrl)
  if (!canonical) return []
  return records.filter(
    (record) =>
      canonicalCheckinSiteUrl(record.site_account?.site_url) === canonical
  )
}
