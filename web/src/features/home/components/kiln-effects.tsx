import { useEffect, useRef, type RefObject } from 'react'

import { GlazeCanvas } from './glaze-canvas'

export default function KilnEffects(props: {
  heroRef: RefObject<HTMLElement | null>
  pointer: boolean
  temperatureRef: RefObject<HTMLSpanElement | null>
  gaugeRef: RefObject<HTMLSpanElement | null>
  stateRef: RefObject<HTMLDivElement | null>
}) {
  const cursorRef = useRef<HTMLDivElement>(null)
  const ringRef = useRef<HTMLSpanElement>(null)
  const dotRef = useRef<HTMLSpanElement>(null)
  const pulseRef = useRef<HTMLSpanElement>(null)
  const igniteRef = useRef<((event: PointerEvent) => void) | null>(null)

  useEffect(() => {
    const hero = props.heroRef.current
    const pulse = pulseRef.current
    if (!hero || !pulse) return
    let pulseFrame = 0
    let tap: {
      id: number
      x: number
      y: number
      startedAt: number
    } | null = null
    const ignite = (event: PointerEvent) => {
      igniteRef.current?.(event)
      pulse.style.left = `${event.clientX}px`
      pulse.style.top = `${event.clientY}px`
      pulse.dataset.active = 'false'
      window.cancelAnimationFrame(pulseFrame)
      pulseFrame = window.requestAnimationFrame(() => {
        pulseFrame = 0
        pulse.dataset.active = 'true'
      })
    }
    const down = (event: PointerEvent) => {
      tap = null
      if (
        !event.isPrimary ||
        event.button !== 0 ||
        (event.target instanceof Element && event.target.closest('a, button'))
      ) {
        return
      }
      if (event.pointerType === 'touch' || event.pointerType === 'pen') {
        tap = {
          id: event.pointerId,
          x: event.clientX,
          y: event.clientY,
          startedAt: performance.now(),
        }
        return
      }
      if (props.pointer && event.pointerType === 'mouse') ignite(event)
    }
    const move = (event: PointerEvent) => {
      if (
        tap &&
        event.pointerId === tap.id &&
        Math.hypot(event.clientX - tap.x, event.clientY - tap.y) > 10
      ) {
        tap = null
      }
    }
    const up = (event: PointerEvent) => {
      const pending = tap
      tap = null
      if (
        !pending ||
        event.pointerId !== pending.id ||
        Math.hypot(event.clientX - pending.x, event.clientY - pending.y) > 10 ||
        performance.now() - pending.startedAt > 500 ||
        (event.target instanceof Element && event.target.closest('a, button'))
      ) {
        return
      }
      ignite(event)
    }
    const cancel = () => {
      tap = null
    }
    // Observe native gestures passively: never capture pointers, prevent
    // defaults or change touch-action, so vertical scrolling stays native.
    hero.addEventListener('pointerdown', down, { passive: true })
    hero.addEventListener('pointermove', move, { passive: true })
    hero.addEventListener('pointerup', up, { passive: true })
    hero.addEventListener('pointercancel', cancel, { passive: true })
    hero.addEventListener('pointerleave', cancel, { passive: true })
    window.addEventListener('blur', cancel)
    return () => {
      hero.removeEventListener('pointerdown', down)
      hero.removeEventListener('pointermove', move)
      hero.removeEventListener('pointerup', up)
      hero.removeEventListener('pointercancel', cancel)
      hero.removeEventListener('pointerleave', cancel)
      window.removeEventListener('blur', cancel)
      window.cancelAnimationFrame(pulseFrame)
    }
  }, [props.heroRef, props.pointer])

  useEffect(() => {
    const hero = props.heroRef.current
    const cursor = cursorRef.current
    const ring = ringRef.current
    const dot = dotRef.current
    if (!props.pointer || !hero || !cursor || !ring || !dot) return

    let frame = 0
    let targetX = 0
    let targetY = 0
    let ringX = 0
    let ringY = 0
    let inside = false
    const follow = () => {
      ringX += (targetX - ringX) * 0.2
      ringY += (targetY - ringY) * 0.2
      ring.style.transform = `translate3d(${ringX}px, ${ringY}px, 0)`
      frame = 0
      if (
        inside &&
        (Math.abs(targetX - ringX) > 0.2 || Math.abs(targetY - ringY) > 0.2)
      ) {
        frame = window.requestAnimationFrame(follow)
      }
    }
    const move = (event: PointerEvent) => {
      if (event.pointerType !== 'mouse') return
      targetX = event.clientX
      targetY = event.clientY
      if (!inside) {
        ringX = targetX
        ringY = targetY
      }
      inside = true
      cursor.dataset.visible = 'true'
      cursor.dataset.interactive = String(
        event.target instanceof Element && !!event.target.closest('a, button')
      )
      dot.style.transform = `translate3d(${targetX}px, ${targetY}px, 0)`
      if (!frame) frame = window.requestAnimationFrame(follow)
    }
    const leave = () => {
      inside = false
      cursor.dataset.visible = 'false'
      window.cancelAnimationFrame(frame)
      frame = 0
    }
    hero.addEventListener('pointermove', move, { passive: true })
    hero.addEventListener('pointerleave', leave)
    window.addEventListener('blur', leave)
    return () => {
      hero.removeEventListener('pointermove', move)
      hero.removeEventListener('pointerleave', leave)
      window.removeEventListener('blur', leave)
      window.cancelAnimationFrame(frame)
    }
  }, [props.heroRef, props.pointer])

  return (
    <>
      <GlazeCanvas
        heroRef={props.heroRef}
        pointer={props.pointer}
        igniteRef={igniteRef}
        temperatureRef={props.temperatureRef}
        gaugeRef={props.gaugeRef}
        stateRef={props.stateRef}
      />
      {props.pointer && (
        <div
          ref={cursorRef}
          className='kiln-cursor'
          data-visible='false'
          aria-hidden='true'
        >
          <span ref={ringRef} className='kiln-cursor-ring' />
          <span ref={dotRef} className='kiln-cursor-dot' />
        </div>
      )}
      <span ref={pulseRef} className='kiln-click-glow' aria-hidden='true' />
    </>
  )
}
