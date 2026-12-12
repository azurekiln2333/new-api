/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { CodeExportProvider } from '@/components/code-export/code-export-provider'
import { RedemptionsMutateDrawer } from '@/features/redemption-codes/components/redemptions-mutate-drawer'
import { RedemptionsProvider } from '@/features/redemption-codes/components/redemptions-provider'

import { GrantSubscriptionDialog } from './dialogs/grant-subscription-dialog'
import { ResetSubscriptionsDialog } from './dialogs/reset-subscriptions-dialog'
import { ToggleStatusDialog } from './dialogs/toggle-status-dialog'
import { SubscriptionsMutateDrawer } from './subscriptions-mutate-drawer'
import { useSubscriptions } from './subscriptions-provider'

export function SubscriptionsDialogs() {
  const { open, setOpen, currentRow, triggerRefresh } = useSubscriptions()
  const isUpdate = open === 'update'

  return (
    <>
      <SubscriptionsMutateDrawer
        open={open === 'create' || isUpdate}
        onOpenChange={(isOpen) => !isOpen && setOpen(null)}
        currentRow={isUpdate ? currentRow || undefined : undefined}
      />
      <CodeExportProvider scope='redemption'>
        <RedemptionsProvider>
          <RedemptionsMutateDrawer
            open={open === 'generate-codes' && !!currentRow}
            initialPlanId={currentRow?.plan.id}
            onOpenChange={(isOpen) => !isOpen && setOpen(null)}
          />
        </RedemptionsProvider>
      </CodeExportProvider>
      <GrantSubscriptionDialog
        open={open === 'grant-subscription'}
        onOpenChange={(isOpen) => !isOpen && setOpen(null)}
        onSuccess={triggerRefresh}
      />
      <ToggleStatusDialog />
      <ResetSubscriptionsDialog />
    </>
  )
}
