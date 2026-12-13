import { useCallback, useEffect, useMemo } from 'react'

import { useAuthStore } from '@/stores/auth-store'

export function useAccountRequestScope() {
  const viewerID = useAuthStore((state) => state.auth.user?.id)
  const viewerRole = useAuthStore((state) => state.auth.user?.role)
  const sessionID = useAuthStore((state) => state.auth.session?.sid ?? '')
  const lifetime = useMemo(
    () => ({
      viewerID,
      viewerRole,
      sessionID,
      controllers: new Set<AbortController>(),
      active: true,
      epoch: 0,
    }),
    [viewerID, viewerRole, sessionID]
  )
  useEffect(() => {
    lifetime.active = true
    // Observe every auth transition, including logout/login between renders.
    // Comparing only the eventual sid would miss leaving and returning to it.
    const unsubscribe = useAuthStore.subscribe((state) => {
      if (
        state.auth.user?.id === viewerID &&
        state.auth.user?.role === viewerRole &&
        (state.auth.session?.sid ?? '') === sessionID
      ) {
        return
      }
      lifetime.epoch += 1
      lifetime.controllers.forEach((controller) => controller.abort())
      lifetime.controllers.clear()
    })
    return () => {
      unsubscribe()
      lifetime.active = false
      lifetime.controllers.forEach((controller) => controller.abort())
      lifetime.controllers.clear()
    }
  }, [lifetime, viewerID, viewerRole, sessionID])

  const begin = useCallback(() => {
    const controller = new AbortController()
    const epoch = lifetime.epoch
    lifetime.controllers.add(controller)
    return {
      signal: controller.signal,
      abort: () => {
        controller.abort()
        lifetime.controllers.delete(controller)
      },
      finish: () => lifetime.controllers.delete(controller),
      isCurrent: () => {
        const current = useAuthStore.getState().auth
        return (
          lifetime.active &&
          lifetime.epoch === epoch &&
          !controller.signal.aborted &&
          viewerRole === 100 &&
          current.user?.id === viewerID &&
          current.user?.role === viewerRole &&
          (current.session?.sid ?? '') === sessionID
        )
      },
    }
  }, [lifetime, viewerID, viewerRole, sessionID])

  const queryKey = useMemo(
    () => ['accounts', viewerID, viewerRole, sessionID] as const,
    [viewerID, viewerRole, sessionID]
  )
  const nativeQueryKey = useMemo(
    () => [...queryKey, 'native'] as const,
    [queryKey]
  )
  return { begin, queryKey, nativeQueryKey }
}
