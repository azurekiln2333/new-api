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

  useEffect(() => {
    const hero = props.heroRef.current
    const cursor = cursorRef.current
    const ring = ringRef.current
    const dot = dotRef.current
    const pulse = pulseRef.current
    if (!props.pointer || !hero || !cursor || !ring || !dot || !pulse) return

    let frame = 0
    let pulseFrame = 0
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
      if (event.pointerType === 'touch') return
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
    const ignite = (event: PointerEvent) => {
      if (
        event.pointerType === 'touch' ||
        (event.target instanceof Element && event.target.closest('a, button'))
      ) {
        return
      }
      pulse.style.left = `${event.clientX}px`
      pulse.style.top = `${event.clientY}px`
      pulse.dataset.active = 'false'
      window.cancelAnimationFrame(pulseFrame)
      pulseFrame = window.requestAnimationFrame(() => {
        pulse.dataset.active = 'true'
      })
    }
    hero.addEventListener('pointermove', move, { passive: true })
    hero.addEventListener('pointerleave', leave)
    hero.addEventListener('pointerdown', ignite, { passive: true })
    window.addEventListener('blur', leave)
    return () => {
      hero.removeEventListener('pointermove', move)
      hero.removeEventListener('pointerleave', leave)
      hero.removeEventListener('pointerdown', ignite)
      window.removeEventListener('blur', leave)
      window.cancelAnimationFrame(frame)
      window.cancelAnimationFrame(pulseFrame)
    }
  }, [props.heroRef, props.pointer])

  return (
    <>
      <GlazeCanvas
        heroRef={props.heroRef}
        pointer={props.pointer}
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
          <span ref={pulseRef} className='kiln-click-glow' />
        </div>
      )}
    </>
  )
}
