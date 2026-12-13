import { useEffect, useRef, type RefObject } from 'react'
import { useTranslation } from 'react-i18next'

import { createGlazeRenderer } from './glaze-renderer'

export function GlazeCanvas(props: {
  heroRef: RefObject<HTMLElement | null>
  pointer: boolean
  igniteRef: RefObject<((event: PointerEvent) => void) | null>
  temperatureRef: RefObject<HTMLSpanElement | null>
  gaugeRef: RefObject<HTMLSpanElement | null>
  stateRef: RefObject<HTMLDivElement | null>
}) {
  const { t } = useTranslation()
  const canvasRef = useRef<HTMLCanvasElement>(null)
  const stable = t('Kiln steady · READY')
  const heating = t('Kiln warming · HEATING')
  const transmuting = t('Kiln transformation · FORGING')

  useEffect(() => {
    const canvas = canvasRef.current
    const hero = props.heroRef.current
    const temperature = props.temperatureRef.current
    const gauge = props.gaugeRef.current
    const state = props.stateRef.current
    const igniteRef = props.igniteRef
    if (!canvas || !hero || !temperature || !gauge || !state) return
    const renderer = createGlazeRenderer(canvas)
    if (!renderer) return
    let frame = 0
    let visible = true
    let contextLost = false
    let lastDraw = 0
    let lastReadout = 0
    let lastMove = 0
    let elapsed = 30
    let heat = 0
    let target = 0.12
    let x = 0.35
    let y = -0.05
    let targetX = x
    let targetY = y
    let previousX = 0
    let previousY = 0
    let burstX = 0
    let burstY = 0
    let burstAge = 9

    const resetReadout = () => {
      temperature.textContent = '1180'
      gauge.style.removeProperty('width')
      gauge.parentElement?.setAttribute('aria-valuenow', '1180')
      state.textContent = stable
      delete state.dataset.hot
      hero.style.removeProperty('--kiln-warmth')
    }
    const loseContext = () => {
      contextLost = true
      window.cancelAnimationFrame(frame)
      frame = 0
      delete canvas.dataset.ready
      resetReadout()
    }

    const move = (event: PointerEvent) => {
      if (event.pointerType !== 'mouse') return
      const bounds = hero.getBoundingClientRect()
      targetX = (event.clientX - bounds.left - bounds.width / 2) / bounds.height
      targetY =
        (bounds.height / 2 - (event.clientY - bounds.top)) / bounds.height
      const speed = Math.hypot(
        event.clientX - previousX,
        event.clientY - previousY
      )
      previousX = event.clientX
      previousY = event.clientY
      lastMove = performance.now()
      target = Math.min(1.1, target + Math.min(speed, 80) * 0.0045)
    }
    const ignite = (event: PointerEvent) => {
      if (contextLost) return
      const bounds = hero.getBoundingClientRect()
      targetX = (event.clientX - bounds.left - bounds.width / 2) / bounds.height
      targetY =
        (bounds.height / 2 - (event.clientY - bounds.top)) / bounds.height
      lastMove = performance.now()
      burstX = targetX
      burstY = targetY
      burstAge = 0
      target = Math.min(1.1, target + 0.5)
    }
    igniteRef.current = ignite
    const draw = (now: number) => {
      frame = 0
      if (!visible || document.hidden || contextLost) return
      const delta = now - lastDraw
      if (delta >= 1000 / 24) {
        const dt = Math.min(0.08, delta / 1000)
        lastDraw = now
        elapsed += dt
        if (now - lastMove > 2500) {
          targetX = 0.38 * Math.cos(elapsed / 5.2) + 0.1
          targetY = 0.22 * Math.sin(elapsed / 3.7)
          target = Math.max(target, 0.18)
        }
        target *= Math.pow(0.4, dt)
        heat += (target - heat) * Math.min(1, dt * 4)
        x += (targetX - x) * Math.min(1, dt * 5)
        y += (targetY - y) * Math.min(1, dt * 5)
        burstAge += dt
        renderer.draw(elapsed, x, y, heat, burstX, burstY, burstAge)
        if (now - lastReadout >= 100) {
          lastReadout = now
          const warmth = Math.max(heat, Math.exp(-burstAge * 1.5))
          const degrees = Math.min(1300, Math.round(1180 + warmth * 110))
          temperature.textContent = String(degrees)
          gauge.style.width = `${Math.min(100, (degrees - 1000) / 3)}%`
          gauge.parentElement?.setAttribute('aria-valuenow', String(degrees))
          state.textContent = stable
          if (warmth > 0.3) state.textContent = heating
          if (warmth > 0.6) state.textContent = transmuting
          state.dataset.hot = String(warmth > 0.6)
          hero.style.setProperty('--kiln-warmth', String(warmth))
        }
      }
      frame = window.requestAnimationFrame(draw)
    }
    const wake = () => {
      if (!visible || document.hidden || contextLost) {
        window.cancelAnimationFrame(frame)
        frame = 0
        return
      }
      if (!frame) {
        lastDraw = performance.now()
        frame = window.requestAnimationFrame(draw)
      }
    }
    const resize = new ResizeObserver(() => {
      if (contextLost || !renderer.resize()) return
      // Resize clears the drawing buffer, so repaint before yielding to the
      // compositor instead of waiting for the next throttled animation frame.
      renderer.draw(elapsed, x, y, heat, burstX, burstY, burstAge)
    })
    resize.observe(canvas)
    renderer.resize()
    renderer.draw(elapsed, x, y, heat, burstX, burstY, burstAge)
    canvas.dataset.ready = 'true'
    const observer = new IntersectionObserver((entries) => {
      visible = entries[0]?.isIntersecting ?? false
      wake()
    })
    observer.observe(hero)
    canvas.addEventListener('webglcontextlost', loseContext)
    document.addEventListener('visibilitychange', wake)
    if (props.pointer) {
      hero.addEventListener('pointermove', move, { passive: true })
    }
    wake()
    return () => {
      observer.disconnect()
      resize.disconnect()
      document.removeEventListener('visibilitychange', wake)
      canvas.removeEventListener('webglcontextlost', loseContext)
      hero.removeEventListener('pointermove', move)
      igniteRef.current = null
      window.cancelAnimationFrame(frame)
      renderer.dispose()
      delete canvas.dataset.ready
      resetReadout()
    }
  }, [
    props.heroRef,
    props.pointer,
    props.igniteRef,
    props.temperatureRef,
    props.gaugeRef,
    props.stateRef,
    stable,
    heating,
    transmuting,
  ])

  return <canvas ref={canvasRef} className='kiln-glaze' aria-hidden='true' />
}
