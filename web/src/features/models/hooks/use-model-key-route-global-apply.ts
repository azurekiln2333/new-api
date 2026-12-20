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
import { useEffect, useState } from 'react'

import { getServerErrorMessage } from '@/lib/server-error-message'

import { getModelKeyRouteGlobalPreview } from '../model-key-route-api'
import type { ModelKeyRouteOrder } from '../types'

type Preview = {
  revision: string
  globalRevision?: string
  error?: string
}

export function useModelKeyRouteGlobalApply(props: {
  model: string
  group: string
  snapshot?: ModelKeyRouteOrder
  available: boolean
  applyGlobal: (revision: string, globalRevision: string) => Promise<boolean>
}) {
  const [requested, setRequested] = useState<string | null>(null)
  const [preview, setPreview] = useState<Preview | null>(null)
  const { model, group, available, snapshot } = props
  const routedModel = snapshot?.model
  const open = available && requested !== null

  useEffect(() => {
    if (!open || !requested) return
    const request = new AbortController()
    void getModelKeyRouteGlobalPreview(model, group, request.signal)
      .then((result) => {
        if (request.signal.aborted) return
        const matches =
          result.model === routedModel &&
          result.group === group &&
          result.revision === requested
        setPreview({
          revision: requested,
          globalRevision: matches ? result.global_revision : undefined,
        })
      })
      .catch((error: unknown) => {
        if (request.signal.aborted) return
        setPreview({
          revision: requested,
          error: getServerErrorMessage(
            error,
            'Failed to load the global Key routing'
          ),
        })
      })
    return () => request.abort()
  }, [open, requested, model, routedModel, group])

  function close() {
    setRequested(null)
    setPreview(null)
  }

  const stale =
    open &&
    (requested !== snapshot?.revision ||
      (!!preview && !preview.error && !preview.globalRevision))
  const canConfirm =
    open &&
    !stale &&
    preview?.revision === requested &&
    !!preview.globalRevision
  return {
    open,
    canConfirm,
    previewError: preview?.error,
    previewStale: stale,
    requestPreview: () => setRequested(snapshot?.revision ?? null),
    close,
    async confirm() {
      if (!canConfirm || !preview?.globalRevision) return
      await props.applyGlobal(preview.revision, preview.globalRevision)
      close()
    },
  }
}
