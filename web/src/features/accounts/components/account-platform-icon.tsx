import { useTranslation } from 'react-i18next'

import { getLobeIcon } from '@/lib/lobe-icon'

import { formatPlatformLabel, platformIconKey } from './account-platform'

/**
 * Platform logo in a fixed box, so account names line up whatever the platform.
 * The logo is the only place a row names its platform.
 */
export function AccountPlatformIcon(props: { platform: string }) {
  const { t } = useTranslation()
  const label = formatPlatformLabel(props.platform)
  return (
    <span
      data-slot='account-platform-icon'
      role='img'
      aria-label={t(label)}
      title={t(label)}
      className='flex size-5 shrink-0 items-center justify-center'
    >
      {getLobeIcon(platformIconKey(props.platform) ?? label, 18)}
    </span>
  )
}
