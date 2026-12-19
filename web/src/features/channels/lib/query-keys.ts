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
/** Channel cache keys shared by actions and routing invalidation. */
export const channelsQueryKeys = {
  all: ['channels'] as const,
  defaultBaseURLs: () =>
    [...channelsQueryKeys.all, 'default_base_urls'] as const,
  lists: () => [...channelsQueryKeys.all, 'list'] as const,
  list: (params: Record<string, unknown>) =>
    [...channelsQueryKeys.lists(), params] as const,
  details: () => [...channelsQueryKeys.all, 'detail'] as const,
  detail: (id: number) => [...channelsQueryKeys.details(), id] as const,
  budgets: () => [...channelsQueryKeys.all, 'budget'] as const,
  budget: (id: number | undefined) =>
    [...channelsQueryKeys.budgets(), 'detail', id] as const,
  budgetSummaries: (ids: number[]) =>
    [...channelsQueryKeys.budgets(), 'page', ids] as const,
  multiKeyStatus: (id: number) =>
    [...channelsQueryKeys.detail(id), 'multi_key_status'] as const,
  usage: () => [...channelsQueryKeys.all, 'usage'] as const,
  usageSummaries: (ids: number[]) =>
    [...channelsQueryKeys.usage(), 'summaries', ids] as const,
  usageDetail: (id: number) =>
    [...channelsQueryKeys.usage(), 'detail', id] as const,
  // One key for the whole visible set: cards and the open details drawer share
  // this single sample, so there is no per-card query and no per-card timer.
  // The id set is part of the key so a page change resamples instead of
  // serving another page's numbers.
  concurrencyFamily: () => [...channelsQueryKeys.all, 'concurrency'] as const,
  concurrency: (ids: number[]) =>
    [...channelsQueryKeys.concurrencyFamily(), ids] as const,
  pluginCredentials: (id: number) =>
    [...channelsQueryKeys.detail(id), 'plugin_credentials'] as const,
  /** The latest per-model fingerprint measurement of one channel. */
  fingerprintSnapshots: (id: number) =>
    [...channelsQueryKeys.detail(id), 'fingerprint_snapshots'] as const,
  /**
   * The bounded page of Key allocations the channel test dropdown is showing.
   * The page is part of the key so two pages never share an entry.
   */
  multiKeyStatusPage: (
    id: number,
    page: number,
    pageSize: number,
    showDisabledKeys = true
  ) =>
    [
      ...channelsQueryKeys.multiKeyStatus(id),
      {
        page,
        page_size: pageSize,
        ...(showDisabledKeys ? {} : { status: 1 }),
      },
    ] as const,
}
