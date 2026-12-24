import type { SiteAccountPlatform } from './site-account'

/** Window event that opens the site account creation dialog. */
export const SITE_ACCOUNT_CREATE_EVENT = 'checkin-site-account:create'

/** Window event that opens the check-in tool import dialog. */
export const CHECKIN_IMPORT_EVENT = 'checkin-import:open'

export type SiteAccountCreateDetail = {
  platform: SiteAccountPlatform
  siteUrl?: string
}

export function openSiteAccountCreate(detail: SiteAccountCreateDetail): void {
  if (typeof window === 'undefined') return
  window.dispatchEvent(
    new CustomEvent<SiteAccountCreateDetail>(SITE_ACCOUNT_CREATE_EVENT, {
      detail,
    })
  )
}

export function openCheckinImport(): void {
  if (typeof window === 'undefined') return
  window.dispatchEvent(new Event(CHECKIN_IMPORT_EVENT))
}
