import { useEffect, useRef, type RefObject } from 'react'

/** A bounded 2D glaze study; the CSS ceramic remains when canvas is unavailable. */
export function GlazeCanvas(props: { heroRef: RefObject<HTMLElement | null> }) {
  const canvasRef = useRef<HTMLCanvasElement>(null)

  useEffect(() => {
    const canvas = canvasRef.current
    const hero = props.heroRef.current
    if (!canvas || !hero) return
    const context = canvas.getContext('2d')
    if (!context) return

    let frame = 0
    let lastDraw = 0
    let visible = true
    let size = 0
    const resize = () => {
      size = Math.max(1, Math.min(480, Math.round(canvas.clientWidth)))
      canvas.width = size
      canvas.height = size
    }
    const draw = (now: number) => {
      frame = 0
      if (!visible || document.hidden) return
      if (now - lastDraw >= 1000 / 24) {
        lastDraw = now
        const time = now / 12000
        context.clearRect(0, 0, size, size)
        context.save()
        context.translate(size / 2, size / 2)
        context.scale(size / 2, size / 2)
        context.rotate(-0.32)
        for (let band = 0; band < 26; band += 1) {
          const radius = 0.29 + band * 0.021
          context.beginPath()
          for (let point = 0; point <= 100; point += 1) {
            const angle = (point / 100) * Math.PI * 2
            const ripple =
              Math.sin(angle * 5 + time + band * 0.18) * 0.016 +
              Math.sin(angle * 3 - time * 0.6) * 0.027
            const x = Math.cos(angle) * (radius + ripple)
            const y = Math.sin(angle) * (radius + ripple) * 0.82
            if (point === 0) context.moveTo(x, y)
            else context.lineTo(x, y)
          }
          context.closePath()
          context.strokeStyle = `rgba(215, 239, 225, ${0.025 + Math.sin(band * 0.8 + time) * 0.015})`
          context.lineWidth = 0.004 + (band % 3) * 0.001
          context.stroke()
        }
        context.restore()
      }
      frame = window.requestAnimationFrame(draw)
    }
    const wake = () => {
      if (!visible || document.hidden) {
        window.cancelAnimationFrame(frame)
        frame = 0
      } else if (!frame) {
        frame = window.requestAnimationFrame(draw)
      }
    }
    const resizeObserver = new ResizeObserver(resize)
    resizeObserver.observe(canvas)
    resize()
    const observer = new IntersectionObserver((entries) => {
      visible = entries[0]?.isIntersecting ?? false
      wake()
    })
    observer.observe(hero)
    document.addEventListener('visibilitychange', wake)
    wake()
    return () => {
      observer.disconnect()
      resizeObserver.disconnect()
      document.removeEventListener('visibilitychange', wake)
      window.cancelAnimationFrame(frame)
    }
  }, [props.heroRef])

  return <canvas ref={canvasRef} className='kiln-glaze' aria-hidden='true' />
}
