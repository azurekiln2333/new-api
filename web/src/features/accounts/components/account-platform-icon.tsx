import { getLobeIcon } from '@/lib/lobe-icon'

import { formatPlatformLabel, platformIconKey } from './account-platform'

/**
 * Platform logo in a fixed box, so account names line up whatever the platform.
 * The platform name itself is the first part of the account subtitle.
 */
export function AccountPlatformIcon(props: { platform: string }) {
  return (
    <span
      data-slot='account-platform-icon'
      aria-hidden='true'
      className='flex size-5 shrink-0 items-center justify-center'
    >
      {getLobeIcon(
        platformIconKey(props.platform) ?? formatPlatformLabel(props.platform),
        18
      )}
    </span>
  )
}
