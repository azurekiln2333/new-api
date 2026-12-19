import { RefreshCw } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import { useChannels } from './channels-provider'

/** All entry points share the provider's one in-flight site-wide operation. */
export function ChannelConcurrencyRefreshButton() {
  const { t } = useTranslation()
  const { refreshChannelConcurrency: action } = useChannels()
  return (
    <Tooltip>
      <TooltipTrigger render={<span className='inline-flex' />}>
        <Button
          type='button'
          variant='outline'
          onClick={() => void action.refresh()}
          disabled={!action.canOperate || action.isRefreshing}
          aria-label={t('Refresh concurrency')}
          aria-busy={action.isRefreshing}
        >
          <RefreshCw
            className={action.isRefreshing ? 'animate-spin' : undefined}
            aria-hidden
          />
          {action.isRefreshing
            ? t('Refreshing concurrency...')
            : t('Refresh concurrency')}
        </Button>
      </TooltipTrigger>
      {!action.canOperate && (
        <TooltipContent>
          {t('No permission to perform this action')}
        </TooltipContent>
      )}
    </Tooltip>
  )
}
