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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  Combobox,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
  useComboboxAnchor,
} from '@/components/ui/combobox'
import { searchUsers } from '@/features/users/api'
import type { User } from '@/features/users/types'
import { useDebounce } from '@/hooks/use-debounce'
import { handleServerError } from '@/lib/handle-server-error'
import {
  createServerError,
  getServerMessage,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { createUserSubscription, getAdminPlans } from '../../api'
import type { CreateUserSubscriptionRequest } from '../../types'
import { SubscriptionGrantFields } from './subscription-grant-fields'

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
  onSuccess?: () => void
}

export function GrantSubscriptionDialog(props: Props) {
  // Unmount the form on close so every grant starts with a free, empty choice.
  return props.open ? <GrantSubscriptionForm {...props} /> : null
}

function GrantSubscriptionForm(props: Props) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const viewer = useAuthStore((state) => state.auth.user)
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const [userKeyword, setUserKeyword] = useState('')
  const keyword = useDebounce(userKeyword.trim(), 300)
  const [selectedUser, setSelectedUser] = useState<User | null>(null)
  const [selectedPlanId, setSelectedPlanId] = useState('')
  const [deductBalance, setDeductBalance] = useState(false)
  const userAnchor = useComboboxAnchor()

  const plans = useQuery({
    queryKey: ['admin-subscription-plans', viewer?.id, sessionID, viewer?.role],
    queryFn: async () => {
      const response = await getAdminPlans()
      if (!response.success) throw createServerError(response)
      return response.data ?? []
    },
  })
  const users = useQuery({
    queryKey: [
      'admin-subscription-user-search',
      viewer?.id,
      sessionID,
      viewer?.role,
      keyword,
    ],
    enabled: keyword.length > 0,
    queryFn: async ({ signal }) => {
      const response = await searchUsers({ keyword, p: 1, page_size: 20 })
      signal.throwIfAborted()
      if (!response.success) throw createServerError(response)
      return response.data?.items ?? []
    },
    retry: false,
  })
  const selectedPlan = plans.data?.find(
    (record) => String(record.plan.id) === selectedPlanId
  )?.plan

  const grant = useMutation({
    mutationFn: async (choice: {
      userId: number
      request: CreateUserSubscriptionRequest
    }) => {
      const response = await createUserSubscription(choice.userId, choice.request)
      if (!response.success) throw createServerError(response)
      return response
    },
    onSuccess: async (response) => {
      toast.success(getServerMessage(response.data) || t('Added successfully'))
      await queryClient.invalidateQueries({
        queryKey: ['admin-effective-subscriptions'],
      })
      props.onSuccess?.()
      props.onOpenChange(false)
    },
    onError: (error) => handleServerError(error, t('Request failed')),
  })
  const searching = keyword !== userKeyword.trim() || users.isFetching
  const userOptions = keyword === userKeyword.trim() ? users.data ?? [] : []

  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => {
        if (!grant.isPending) props.onOpenChange(open)
      }}
      title={t('Grant subscription')}
      description={t(
        'Choose a user and a plan. The grant is free unless you deduct the plan price from the user balance.'
      )}
      contentClassName='sm:max-w-lg'
      showCloseButton={!grant.isPending}
      footer={
        <>
          <Button
            variant='outline'
            onClick={() => props.onOpenChange(false)}
            disabled={grant.isPending}
          >
            {t('Cancel')}
          </Button>
          <Button
            onClick={() => {
              if (!selectedUser || !selectedPlan || grant.isPending) return
              grant.mutate({
                userId: selectedUser.id,
                request: {
                  plan_id: selectedPlan.id,
                  ...(deductBalance ? { deduct_balance: true } : {}),
                },
              })
            }}
            disabled={grant.isPending || !selectedUser || !selectedPlan}
            aria-busy={grant.isPending}
          >
            <Plus className='h-4 w-4' aria-hidden='true' />
            {t('Grant subscription')}
          </Button>
        </>
      }
    >
      <div className='space-y-4'>
        <div className='space-y-2'>
          <label
            className='text-sm font-medium'
            htmlFor='grant-subscription-user'
          >
            {t('User')}
          </label>
          <Combobox<User>
            items={userOptions}
            value={selectedUser}
            inputValue={userKeyword}
            onValueChange={(user) => {
              setSelectedUser(user)
              if (user) setUserKeyword(user.username)
            }}
            onInputValueChange={(value, details) => {
              if (details.reason !== 'input-change') return
              setUserKeyword(value)
              setSelectedUser(null)
            }}
            filter={null}
            disabled={grant.isPending}
            itemToStringLabel={(user) => user.username}
            isItemEqualToValue={(item, value) => item.id === value.id}
          >
            <div ref={userAnchor} className='min-w-0'>
              <ComboboxInput
                id='grant-subscription-user'
                placeholder={t('Search user by name or ID')}
                aria-label={t('Select user')}
                aria-busy={searching}
                disabled={grant.isPending}
                className='h-full min-h-8 w-full'
              />
            </div>
            <ComboboxContent anchor={userAnchor}>
              <ComboboxEmpty>
                {searching ? t('Loading...') : t('No Users Found')}
              </ComboboxEmpty>
              <ComboboxList>
                {(user: User) => (
                  <ComboboxItem key={user.id} value={user}>
                    <span className='min-w-0 break-words'>
                      {user.display_name
                        ? `${user.username} (${user.display_name})`
                        : user.username}
                      <span className='text-muted-foreground block text-xs'>
                        {t('ID')}: {user.id}
                      </span>
                    </span>
                  </ComboboxItem>
                )}
              </ComboboxList>
            </ComboboxContent>
          </Combobox>
        </div>
        <SubscriptionGrantFields
          plans={plans.data ?? []}
          selectedPlanId={selectedPlanId}
          onPlanChange={setSelectedPlanId}
          deductBalance={deductBalance}
          onDeductBalanceChange={setDeductBalance}
          disabled={plans.isLoading || grant.isPending}
        />
      </div>
    </Dialog>
  )
}
