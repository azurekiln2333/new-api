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
import React, { useState } from 'react'

import { hasPermission } from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { CodeBatchHistoryDialog } from './code-batch-history-dialog'
import type { CodeExportScope, CodeExportFilters } from './code-export-api'
import {
  CodeExportDialog,
  type CodeExportSelection,
} from './code-export-dialog'

type CodeExportContextValue = {
  /** Export an explicit selection, from the current page or across pages. */
  exportIds: (ids: number[]) => void
  /** Export every code of one historical create batch. */
  exportBatch: (operationId: string) => void
  /** Export everything matching the active filters, across all pages. */
  exportFiltered: (filters: CodeExportFilters) => void
  /** Open the batch history so a lost create response can be recovered. */
  openHistory: () => void
}

const CodeExportContext = React.createContext<CodeExportContextValue | null>(
  null
)

type CodeExportProviderProps = {
  scope: CodeExportScope
  children: React.ReactNode
}

/** Keep open selections and clipboard work inside the current viewer boundary. */
export function CodeExportProvider(props: CodeExportProviderProps) {
  const user = useAuthStore((state) => state.auth.user)
  const sessionID = useAuthStore((state) => state.auth.session?.sid)
  const canExport =
    (user?.role ?? 0) >= ROLE.ADMIN &&
    (props.scope === 'redemption' || hasPermission(user, 'invitation', 'read'))

  return (
    <CodeExportHost
      key={JSON.stringify([
        props.scope,
        user?.id,
        sessionID,
        user?.role,
        canExport,
      ])}
      scope={props.scope}
      canExport={canExport}
    >
      {props.children}
    </CodeExportHost>
  )
}

/** Shared row, bulk, filtered and historical export state for one viewer. */
function CodeExportHost(
  props: CodeExportProviderProps & { canExport: boolean }
) {
  const [selection, setSelection] = useState<CodeExportSelection | null>(null)
  const [historyOpen, setHistoryOpen] = useState(false)

  const value: CodeExportContextValue = {
    exportIds: (ids) => {
      if (!props.canExport || ids.length === 0) return
      setHistoryOpen(false)
      setSelection({ kind: 'ids', ids: [...ids] })
    },
    exportBatch: (operationId) => {
      if (!props.canExport || !operationId) return
      setHistoryOpen(false)
      setSelection({ kind: 'batch', operationId })
    },
    exportFiltered: (filters) => {
      if (!props.canExport) return
      setHistoryOpen(false)
      setSelection({ kind: 'filter', ...filters })
    },
    openHistory: () => {
      if (!props.canExport) return
      setSelection(null)
      setHistoryOpen(true)
    },
  }

  return (
    <CodeExportContext value={value}>
      {props.children}
      {selection && (
        <CodeExportDialog
          key={JSON.stringify(selection)}
          scope={props.scope}
          selection={selection}
          onClose={() => setSelection(null)}
        />
      )}
      {historyOpen && (
        <CodeBatchHistoryDialog
          scope={props.scope}
          onExportBatch={value.exportBatch}
          onClose={() => setHistoryOpen(false)}
        />
      )}
    </CodeExportContext>
  )
}

// eslint-disable-next-line react-refresh/only-export-components
export const useCodeExport = () => {
  const context = React.useContext(CodeExportContext)
  if (!context) {
    throw new Error('useCodeExport has to be used within <CodeExportProvider>')
  }
  return context
}
