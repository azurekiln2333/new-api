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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useLayoutEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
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
import type { User } from '@/features/users/types'
import { useDebounce } from '@/hooks/use-debounce'
import { handleServerError } from '@/lib/handle-server-error'
import {
  createServerError,
  getServerErrorMessage,
  getServerMessage,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  assertSubscriptionAdminIdentity,
  createUserSubscription,
  getAdminPlans,
  getSubscriptionAdminIdentity,
  isSubscriptionAdminIdentityCurrent,
  searchSubscriptionGrantUsers,
} from '../../api'
import { SubscriptionGrantFields } from './subscription-grant-fields'

interface Props {
  open: boolean
  onOpenChange: (open: boolean) => void
  onSuccess?: () => void
}

export function GrantSubscriptionDialog(props: Props) {
  const actor = useAuthStore((state) => state.auth.user)
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const identity = getSubscriptionAdminIdentity(actor, sessionID)
  if (!props.open || !identity) {
    return null
  }
  return <GrantSubscriptionForm key={identity} {...props} identity={identity} />
}

function GrantSubscriptionForm(props: Props & { identity: string }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const mounted = useRef(true)
  const submitting = useRef(false)
  const [pending, setPending] = useState(false)
  const [userKeyword, setUserKeyword] = useState('')
  const keyword = useDebounce(userKeyword.trim(), 300)
  const [selectedUser, setSelectedUser] = useState<User | null>(null)
  const [selectedPlanId, setSelectedPlanId] = useState('')
  const [deductBalance, setDeductBalance] = useState(false)
  const anchor = useComboboxAnchor()
  useLayoutEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])

  const isCurrentOwner = () =>
    mounted.current && isSubscriptionAdminIdentityCurrent(props.identity)
  const assertCurrentOwner = () => {
    if (!mounted.current) {
      throw new DOMException('Aborted', 'AbortError')
    }
    assertSubscriptionAdminIdentity(props.identity)
  }
  const plans = useQuery({
    queryKey: ['admin-subscription-plans', props.identity, 'grant'],
    queryFn: async ({ signal }) => {
      signal.throwIfAborted()
      assertCurrentOwner()
      const response = await getAdminPlans(signal)
      signal.throwIfAborted()
      assertCurrentOwner()
      if (!response.success || !Array.isArray(response.data)) {
        throw createServerError(response, t('Loading failed'))
      }
      return response.data
    },
    retry: false,
    meta: { errorToast: false },
  })
  const users = useQuery({
    queryKey: ['admin-subscription-user-search', props.identity, keyword],
    enabled: keyword.length > 0,
    queryFn: async ({ signal }) => {
      signal.throwIfAborted()
      assertCurrentOwner()
      const response = await searchSubscriptionGrantUsers(keyword, signal)
      signal.throwIfAborted()
      assertCurrentOwner()
      if (
        !response.success ||
        !response.data ||
        !Array.isArray(response.data.items)
      ) {
        throw createServerError(response, t('Loading failed'))
      }
      return response.data.items
    },
    retry: false,
    meta: { errorToast: false },
  })
  const selectedPlan = plans.data?.find(
    (record) => String(record.plan.id) === selectedPlanId
  )?.plan
  const searching = keyword !== userKeyword.trim() || users.isFetching
  const userOptions =
    keyword === userKeyword.trim() && !users.isError ? (users.data ?? []) : []
  const canGrant =
    !pending &&
    plans.isSuccess &&
    !plans.isFetching &&
    users.isSuccess &&
    !searching &&
    !!selectedUser &&
    userOptions.some((user) => user.id === selectedUser.id) &&
    !!selectedPlan

  const handleGrant = async () => {
    if (
      submitting.current ||
      !canGrant ||
      !selectedUser ||
      !selectedPlan ||
      !isCurrentOwner()
    ) {
      return
    }
    assertCurrentOwner()
    submitting.current = true
    setPending(true)
    try {
      const response = await createUserSubscription(
        selectedUser.id,
        {
          plan_id: selectedPlan.id,
          ...(deductBalance ? { deduct_balance: true } : {}),
        },
        assertCurrentOwner
      )
      assertCurrentOwner()
      if (!response.success) {
        throw createServerError(response, t('Request failed'))
      }
      await queryClient.invalidateQueries({
        queryKey: ['admin-effective-subscriptions'],
      })
      assertCurrentOwner()
      toast.success(getServerMessage(response.data) || t('Added successfully'))
      props.onSuccess?.()
      assertCurrentOwner()
      props.onOpenChange(false)
    } catch (error) {
      if (isCurrentOwner()) {
        handleServerError(error, t('Request failed'))
      }
    } finally {
      if (isCurrentOwner()) {
        submitting.current = false
        setPending(false)
      }
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!pending && isCurrentOwner()) {
          props.onOpenChange(open)
        }
      }}
      title={t('Grant subscription')}
      description={t(
        'Choose a user and a plan. The grant is free unless you deduct the plan price from the user balance.'
      )}
      contentClassName='sm:max-w-lg'
      showCloseButton={!pending}
      footer={
        <>
          <Button
            variant='outline'
            onClick={() => {
              if (isCurrentOwner()) {
                props.onOpenChange(false)
              }
            }}
            disabled={pending}
          >
            {t('Cancel')}
          </Button>
          <Button
            onClick={() => void handleGrant()}
            disabled={!canGrant}
            aria-busy={pending}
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
            inputValue={selectedUser?.username ?? userKeyword}
            onValueChange={setSelectedUser}
            onInputValueChange={(value, details) => {
              if (details.reason !== 'input-change') {
                return
              }
              setUserKeyword(value)
              setSelectedUser(null)
            }}
            filter={null}
            disabled={pending}
            itemToStringLabel={(user) => user.username}
            isItemEqualToValue={(item, value) => item.id === value.id}
          >
            <div ref={anchor} className='min-w-0'>
              <ComboboxInput
                id='grant-subscription-user'
                placeholder={t('Search user by name or ID')}
                aria-label={t('Select user')}
                aria-busy={searching}
                disabled={pending}
                className='h-full min-h-8 w-full'
              />
            </div>
            <ComboboxContent anchor={anchor}>
              <ComboboxEmpty>
                {searching ? t('Loading...') : null}
                {!searching && users.isSuccess ? t('No Users Found') : null}
              </ComboboxEmpty>
              <ComboboxList>
                {(user: User) => (
                  <ComboboxItem key={user.id} value={user}>
                    <span className='min-w-0 [overflow-wrap:anywhere]'>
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
          {users.isError && !searching && (
            <ErrorState
              description={getServerErrorMessage(
                users.error,
                t('Loading failed')
              )}
              onRetry={() => void users.refetch()}
              className='min-h-24'
            />
          )}
        </div>
        {plans.isError && (
          <ErrorState
            description={getServerErrorMessage(
              plans.error,
              t('Loading failed')
            )}
            onRetry={() => void plans.refetch()}
            className='min-h-24'
          />
        )}
        <SubscriptionGrantFields
          plans={plans.isError ? [] : (plans.data ?? [])}
          selectedPlanId={selectedPlanId}
          onPlanChange={setSelectedPlanId}
          deductBalance={deductBalance}
          onDeductBalanceChange={setDeductBalance}
          disabled={!plans.isSuccess || plans.isFetching || pending}
        />
      </div>
    </Dialog>
  )
}
