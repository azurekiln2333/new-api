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

import type { ProxyView } from '../types'
import type { ProxyQuality } from './use-proxy-quality'
import type { ProxyTests } from './use-proxy-tests'

export interface ProxyRowActions {
  tests: ProxyTests
  quality: ProxyQuality
  onDetails: (proxy: ProxyView) => void
  onEdit: (proxy: ProxyView) => void
  onDelete: (proxy: ProxyView) => void
}

/**
 * What the cells of the proxy table can do. The cells read it from here so the
 * column definitions stay the same while a test runs: new definitions would
 * rebuild every cell and drop the keyboard focus.
 */
export const ProxyRowContext = createContext<ProxyRowActions | null>(null)

export function useProxyRowActions(): ProxyRowActions {
  const value = useContext(ProxyRowContext)
  if (!value) throw new Error('Proxy rows require a proxy table')
  return value
}
