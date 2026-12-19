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
import { useEffect, useRef } from 'react'

declare global {
  interface Window {
    turnstile?: {
      render: (
        element: HTMLElement,
        options: Record<string, unknown>
      ) => string | undefined
      reset?: (widgetId?: string) => void
      remove?: (widgetId?: string) => void
    }
  }
}

interface TurnstileProps {
  siteKey: string
  onVerify: (token: string) => void
  onExpire?: () => void
  /** Cloudflare action checked by the server; omitted keeps the default widget. */
  action?: string
  /**
   * When set, the widget is reset and its next token is requested whenever
   * this value changes, after a single-use token has been submitted.
   */
  resetKey?: number
  className?: string
}

export function Turnstile({
  siteKey,
  onVerify,
  onExpire,
  action,
  resetKey,
  className,
}: TurnstileProps) {
  const ref = useRef<HTMLDivElement | null>(null)
  const widgetId = useRef<string | undefined>(undefined)
  const presentedResetKey = useRef(resetKey)
  // Callbacks live in refs so a parent re-render with inline callbacks never
  // tears down a rendered widget; the widget is rebuilt only when the site
  // key or the action changes.
  const onVerifyRef = useRef(onVerify)
  const onExpireRef = useRef(onExpire)
  useEffect(() => {
    onVerifyRef.current = onVerify
    onExpireRef.current = onExpire
  }, [onVerify, onExpire])

  useEffect(() => {
    const container = ref.current
    if (!container) return
    let active = true
    const render = () => {
      if (!active || !window.turnstile) return
      container.replaceChildren()
      try {
        const options: Record<string, unknown> = {
          sitekey: siteKey,
          callback: (token: string) => {
            if (active) onVerifyRef.current(token)
          },
          'error-callback': () => {
            if (active) onExpireRef.current?.()
          },
          'expired-callback': () => {
            if (active) onExpireRef.current?.()
          },
        }
        if (action) options.action = action
        widgetId.current = window.turnstile.render(container, options)
      } catch {
        /* empty */
      }
    }
    const removeWidget = () => {
      active = false
      if (widgetId.current !== undefined) {
        window.turnstile?.remove?.(widgetId.current)
        widgetId.current = undefined
      }
    }

    if (window.turnstile) {
      render()
      return removeWidget
    }
    const scriptId = 'cf-turnstile'
    const script = document.getElementById(scriptId)
    if (script) {
      script.addEventListener('load', render, { once: true })
      return () => {
        script.removeEventListener('load', render)
        removeWidget()
      }
    }
    const s = document.createElement('script')
    s.id = scriptId
    s.src =
      'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'
    s.async = true
    s.defer = true
    s.onload = () => render()
    document.head.appendChild(s)
    return () => {
      s.onload = null
      removeWidget()
    }
  }, [siteKey, action])

  // An explicit reset reuses the existing widget: Cloudflare issues a fresh
  // token for the same widget id and the callbacks stay attached.
  useEffect(() => {
    if (resetKey === undefined || resetKey === presentedResetKey.current) return
    presentedResetKey.current = resetKey
    if (widgetId.current !== undefined) {
      window.turnstile?.reset?.(widgetId.current)
    }
  }, [resetKey])

  return <div ref={ref} className={className} />
}
