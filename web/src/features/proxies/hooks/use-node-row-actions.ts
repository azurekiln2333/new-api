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
import { createContext, useContext } from 'react'

import type { SubscriptionNodeRow } from '../lib/subscription-nodes'
import type { NodeSwitches } from './use-node-switches'
import type { ProxyQuality } from './use-proxy-quality'
import type { ProxyTests } from './use-proxy-tests'
import type { SubscriptionRefresh } from './use-subscription-refresh'

/** Work on the subscriptions that goes on while another tab is open. */
export interface SubscriptionWork {
  tests: ProxyTests
  quality: ProxyQuality
  switches: NodeSwitches
  refresh: SubscriptionRefresh
}

export interface NodeRowActions extends SubscriptionWork {
  /** An engine is set up. Without one no node can be enabled. */
  engineConfigured: boolean
  onDetails: (node: SubscriptionNodeRow) => void
  onOpenEngine: () => void
}

/** What the rows of the subscription nodes can do. Like the proxy table, the
 * cells read it from here so the column definitions never change. */
export const NodeRowContext = createContext<NodeRowActions | null>(null)

export function useNodeRowActions(): NodeRowActions {
  const value = useContext(NodeRowContext)
  if (!value) throw new Error('Subscription nodes require a node list')
  return value
}
