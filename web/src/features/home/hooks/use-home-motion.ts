import { useEffect, useState } from 'react'

/** Decorative effects follow live device and accessibility preferences. */
export function useHomeMotion() {
  const [preferences, setPreferences] = useState({
    animate: false,
    pointer: false,
  })

  useEffect(() => {
    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)')
    const fine = window.matchMedia('(hover: hover) and (pointer: fine)')
    const update = () => {
      setPreferences({
        animate: !reduced.matches && fine.matches,
        pointer: !reduced.matches && fine.matches,
      })
    }
    update()
    reduced.addEventListener('change', update)
    fine.addEventListener('change', update)
    return () => {
      reduced.removeEventListener('change', update)
      fine.removeEventListener('change', update)
    }
  }, [])

  return preferences
}
