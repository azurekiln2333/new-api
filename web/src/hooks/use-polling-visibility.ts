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
import { focusManager } from '@tanstack/react-query'
import {
  useEffect,
  useState,
  useSyncExternalStore,
  type Dispatch,
  type SetStateAction,
} from 'react'

function isPageVisible(): boolean {
  return focusManager.isFocused()
}

export function usePageVisible(): boolean {
  return useSyncExternalStore(
    focusManager.subscribe,
    isPageVisible,
    () => false
  )
}

/** Gate data observers, not their UI: collapsed/off-screen content stays mounted. */
export function usePollingVisibility<T extends Element>(): {
  ref: Dispatch<SetStateAction<T | null>>
  visible: boolean
} {
  const [element, ref] = useState<T | null>(null)
  const [intersecting, setIntersecting] = useState(
    () => typeof IntersectionObserver === 'undefined'
  )
  const pageVisible = usePageVisible()

  useEffect(() => {
    if (!element || typeof IntersectionObserver === 'undefined') return
    let active = true
    const observer = new IntersectionObserver(([entry]) => {
      if (active) setIntersecting(entry?.isIntersecting ?? false)
    })
    observer.observe(element)
    return () => {
      active = false
      observer.disconnect()
    }
  }, [element])

  return { ref, visible: pageVisible && intersecting }
}
