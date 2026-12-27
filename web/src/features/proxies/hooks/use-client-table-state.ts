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
import type {
  ColumnFiltersState,
  PaginationState,
  Row,
  RowSelectionState,
  SortingState,
  Updater,
} from '@tanstack/react-table'
import { useCallback, useState } from 'react'

/** Column filter of the toolbar's checkbox lists. */
export function matchesOption<T>(
  row: Row<T>,
  columnId: string,
  options: string[]
): boolean {
  const value = row.getValue<string | string[]>(columnId)
  return Array.isArray(value)
    ? value.some((item) => options.includes(item))
    : options.includes(value)
}

/**
 * State of a table whose rows are all loaded. A new filter starts on the first
 * page without the rows that were selected before it, while a background
 * refresh of the rows keeps both the page and the selection.
 */
export function useClientTableState(options: {
  pageSize: number
  sorting: SortingState | (() => SortingState)
}) {
  const [pagination, setPagination] = useState<PaginationState>({
    pageIndex: 0,
    pageSize: options.pageSize,
  })
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({})
  const [columnFilters, setColumnFilters] = useState<ColumnFiltersState>([])
  const [globalFilter, setGlobalFilter] = useState('')
  const [sorting, setSorting] = useState(options.sorting)
  const showFirstPage = () =>
    setPagination((previous) => ({ ...previous, pageIndex: 0 }))
  const ensurePageInRange = useCallback((pageCount: number) => {
    setPagination((previous) =>
      previous.pageIndex < Math.max(pageCount, 1)
        ? previous
        : { ...previous, pageIndex: Math.max(pageCount - 1, 0) }
    )
  }, [])

  return {
    autoResetPageIndex: false,
    ensurePageInRange,
    pagination,
    onPaginationChange: setPagination,
    rowSelection,
    onRowSelectionChange: setRowSelection,
    columnFilters,
    onColumnFiltersChange: (update: Updater<ColumnFiltersState>) => {
      setColumnFilters(update)
      setRowSelection({})
      showFirstPage()
    },
    globalFilter,
    onGlobalFilterChange: (update: Updater<string>) => {
      setGlobalFilter(update)
      setRowSelection({})
      showFirstPage()
    },
    sorting,
    onSortingChange: (update: Updater<SortingState>) => {
      setSorting(update)
      showFirstPage()
    },
  }
}
