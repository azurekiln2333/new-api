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
import type { AxiosResponse } from 'axios'

import type { GetUsersResponse } from '@/features/users/types'
import { api, type ApiRequestConfig } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import {
  createServerError,
  getServerErrorMessage,
  getServerMessage,
} from '@/lib/server-error-message'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

import type {
  ApiResponse,
  PlanRecord,
  PlanPayload,
  UserSubscriptionRecord,
  UserSubscriptionCancelResult,
  EffectiveSubscriptionPage,
  CreateUserSubscriptionRequest,
  ResetUserSubscriptionsRequest,
  ResetPlanSubscriptionsRequest,
  SubscriptionResetResult,
  SubscriptionPayResponse,
  SubscriptionPayRequest,
  SelfSubscriptionData,
} from './types'

// Administrative drafts and asynchronous work belong to one live browser
// actor, not just an account or a refreshed access-token string.
export function getSubscriptionAdminIdentity(
  user: Pick<AuthUser, 'id' | 'role'> | null,
  sessionID?: string
): string | null {
  if (
    !user ||
    !Number.isSafeInteger(user.id) ||
    user.id <= 0 ||
    !Number.isSafeInteger(user.role) ||
    user.role < ROLE.ADMIN ||
    !sessionID
  ) {
    return null
  }
  return JSON.stringify([user.id, sessionID, user.role])
}

export function isSubscriptionAdminIdentityCurrent(identity: string): boolean {
  const auth = useAuthStore.getState().auth
  return getSubscriptionAdminIdentity(auth.user, auth.session?.sid) === identity
}

export function assertSubscriptionAdminIdentity(identity: string): void {
  if (!isSubscriptionAdminIdentityCurrent(identity)) {
    throw new DOMException('Aborted', 'AbortError')
  }
}

// The shared client resolves credentials asynchronously, including refresh.
// Recheck the original owner at serialization, immediately before transport,
// and never replay an administrative mutation after a 401.
async function subscriptionAdminMutation<T>(
  assertCurrentOwner: () => void,
  request: (config: ApiRequestConfig) => Promise<AxiosResponse<T>>
): Promise<AxiosResponse<T>> {
  assertCurrentOwner()
  const controller = new AbortController()
  const unsubscribe = useAuthStore.subscribe(() => {
    try {
      assertCurrentOwner()
    } catch {
      controller.abort()
    }
  })
  const transforms = api.defaults.transformRequest ?? []
  try {
    const response = await request({
      signal: controller.signal,
      singleUseAuthorization: true,
      skipErrorHandler: true,
      transformRequest: [
        ...(Array.isArray(transforms) ? transforms : [transforms]),
        (data: unknown) => {
          controller.signal.throwIfAborted()
          assertCurrentOwner()
          return data
        },
      ],
    })
    controller.signal.throwIfAborted()
    assertCurrentOwner()
    return response
  } finally {
    unsubscribe()
  }
}

// ============================================================================
// Admin Plan Management
// ============================================================================

export async function getAdminPlans(
  signal?: AbortSignal
): Promise<ApiResponse<PlanRecord[]>> {
  const res = signal
    ? await api.get('/api/subscription/admin/plans', { signal })
    : await api.get('/api/subscription/admin/plans')
  return res.data
}

export async function createPlan(
  data: PlanPayload
): Promise<ApiResponse<PlanRecord>> {
  const res = await api.post('/api/subscription/admin/plans', data)
  return res.data
}

export async function updatePlan(
  id: number,
  data: PlanPayload
): Promise<ApiResponse<PlanRecord>> {
  const res = await api.put(`/api/subscription/admin/plans/${id}`, data)
  return res.data
}

export async function patchPlanStatus(
  id: number,
  enabled: boolean
): Promise<ApiResponse> {
  const res = await api.patch(`/api/subscription/admin/plans/${id}`, {
    enabled,
  })
  return res.data
}

// ============================================================================
// Admin User Subscription Management
// ============================================================================

export async function getEffectiveSubscriptionUsers(
  params: { p: number; page_size: number; plan_id?: number },
  signal?: AbortSignal
): Promise<ApiResponse<EffectiveSubscriptionPage>> {
  const res = await api.get('/api/subscription/admin/active-users', {
    params,
    signal,
  })
  return res.data
}

export async function searchSubscriptionGrantUsers(
  keyword: string,
  signal: AbortSignal
): Promise<GetUsersResponse> {
  const params = new URLSearchParams({
    keyword,
    group: '',
    p: '1',
    page_size: '20',
  })
  const res = await api.get<GetUsersResponse>(
    `/api/user/search?${params.toString()}`,
    { signal }
  )
  return res.data
}

export async function getUserSubscriptions(
  userId: number,
  signal?: AbortSignal
): Promise<ApiResponse<UserSubscriptionRecord[]>> {
  const path = `/api/subscription/admin/users/${userId}/subscriptions`
  const res = signal ? await api.get(path, { signal }) : await api.get(path)
  return res.data
}

export async function createUserSubscription(
  userId: number,
  data: CreateUserSubscriptionRequest,
  assertCurrentOwner?: () => void
): Promise<ApiResponse<{ message?: string }>> {
  const path = `/api/subscription/admin/users/${userId}/subscriptions`
  const res = assertCurrentOwner
    ? await subscriptionAdminMutation<ApiResponse<{ message?: string }>>(
        assertCurrentOwner,
        (config) => api.post(path, data, config)
      )
    : await api.post(path, data)
  return res.data
}

export async function invalidateUserSubscription(
  subId: number,
  assertCurrentOwner?: () => void
): Promise<ApiResponse<{ message?: string }>> {
  const path = `/api/subscription/admin/user_subscriptions/${subId}/invalidate`
  const res = assertCurrentOwner
    ? await subscriptionAdminMutation<ApiResponse<{ message?: string }>>(
        assertCurrentOwner,
        (config) => api.post(path, undefined, config)
      )
    : await api.post(path)
  return res.data
}

// Invalidate retains history. Check the original operation owner before every
// chunk and dispatch so later chunks never borrow a replacement actor's session.
export async function cancelUserSubscriptions(
  subscriptionIds: number[],
  assertCurrentOwner: () => void
): Promise<UserSubscriptionCancelResult> {
  const result: UserSubscriptionCancelResult = {
    cancelled: [],
    failed: [],
    notices: [],
  }
  for (let start = 0; start < subscriptionIds.length; start += 10) {
    assertCurrentOwner()
    const batch = subscriptionIds.slice(start, start + 10)
    const settled = await Promise.allSettled(
      batch.map(async (id) => {
        assertCurrentOwner()
        const response = await invalidateUserSubscription(
          id,
          assertCurrentOwner
        )
        assertCurrentOwner()
        if (!response.success) {
          throw createServerError(response)
        }
        return getServerMessage(response.data)
      })
    )
    assertCurrentOwner()
    for (const [index, subscriptionId] of batch.entries()) {
      const item = settled[index]
      if (item.status === 'rejected') {
        result.failed.push({
          subscriptionId,
          message: getServerErrorMessage(item.reason),
        })
      } else {
        result.cancelled.push(subscriptionId)
        if (item.value && !result.notices.includes(item.value)) {
          result.notices.push(item.value)
        }
      }
    }
  }
  return result
}

export async function deleteUserSubscription(
  subId: number,
  assertCurrentOwner?: () => void
): Promise<ApiResponse> {
  const path = `/api/subscription/admin/user_subscriptions/${subId}`
  const res = assertCurrentOwner
    ? await subscriptionAdminMutation<ApiResponse>(
        assertCurrentOwner,
        (config) => api.delete(path, config)
      )
    : await api.delete(path)
  return res.data
}

export async function resetUserSubscriptionsByPlan(
  userId: number,
  data: ResetUserSubscriptionsRequest,
  assertCurrentOwner?: () => void
): Promise<ApiResponse<SubscriptionResetResult>> {
  const path = `/api/subscription/admin/users/${userId}/subscriptions/reset`
  const res = assertCurrentOwner
    ? await subscriptionAdminMutation<ApiResponse<SubscriptionResetResult>>(
        assertCurrentOwner,
        (config) => api.post(path, data, config)
      )
    : await api.post(path, data)
  return res.data
}

export async function resetPlanSubscriptions(
  planId: number,
  data: ResetPlanSubscriptionsRequest
): Promise<ApiResponse<SubscriptionResetResult>> {
  const res = await api.post(
    `/api/subscription/admin/plans/${planId}/subscriptions/reset`,
    data
  )
  return res.data
}

// ============================================================================
// User-facing Subscription Payment
// ============================================================================

export async function paySubscriptionStripe(
  data: SubscriptionPayRequest
): Promise<SubscriptionPayResponse> {
  const res = await api.post('/api/subscription/stripe/pay', data)
  return res.data
}

export async function paySubscriptionCreem(
  data: SubscriptionPayRequest
): Promise<SubscriptionPayResponse> {
  const res = await api.post('/api/subscription/creem/pay', data)
  return res.data
}

export async function paySubscriptionWaffoPancake(
  data: SubscriptionPayRequest
): Promise<SubscriptionPayResponse> {
  const res = await api.post('/api/subscription/waffo-pancake/pay', data)
  return res.data
}

export async function paySubscriptionBalance(
  data: SubscriptionPayRequest
): Promise<SubscriptionPayResponse> {
  const res = await api.post('/api/subscription/balance/pay', data)
  return res.data
}

// Mints a Pancake OnetimeProduct (see controller for the OnetimeProduct vs
// SubscriptionProduct rationale) using persisted creds + StoreID.
export async function createWaffoPancakeSubscriptionProduct(data: {
  name: string
  amount: string
}): Promise<
  ApiResponse<{ product_id: string; product_name: string; store_id: string }>
> {
  const res = await api.post(
    '/api/option/waffo-pancake/subscription-product',
    data
  )
  return res.data
}

// Returns the OnetimeProducts in the saved Pancake store; empty when the
// gateway isn't fully configured.
export async function listWaffoPancakeSubscriptionProductOptions(): Promise<
  ApiResponse<{
    store_id: string
    products: { id: string; name: string; status: string }[]
  }>
> {
  const res = await api.get(
    '/api/option/waffo-pancake/subscription-product-options'
  )
  return res.data
}

export async function paySubscriptionEpay(
  data: SubscriptionPayRequest & { payment_method: string }
): Promise<SubscriptionPayResponse & { url?: string }> {
  const res = await api.post('/api/subscription/epay/pay', data)
  return {
    ...res.data,
    url: res.data.url || (res as unknown as { url?: string }).url,
  }
}

// ============================================================================
// User Self Subscriptions
// ============================================================================

export async function getSelfSubscriptions(): Promise<
  ApiResponse<UserSubscriptionRecord[]>
> {
  const res = await api.get('/api/subscription/self')
  return res.data
}

export async function getSelfSubscriptionFull(): Promise<
  ApiResponse<SelfSubscriptionData>
> {
  const res = await api.get('/api/subscription/self')
  return res.data
}

export async function getPublicPlans(): Promise<ApiResponse<PlanRecord[]>> {
  const res = await api.get('/api/subscription/plans')
  return res.data
}

export async function updateBillingPreference(
  preference: string
): Promise<ApiResponse<{ billing_preference?: string }>> {
  const res = await api.put('/api/subscription/self/preference', {
    billing_preference: preference,
  })
  return res.data
}

export async function getGroups(): Promise<ApiResponse<string[]>> {
  const res = await api.get('/api/group')
  return res.data
}
