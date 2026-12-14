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
/**
 * Pure helpers of the shared raw-request viewer. They keep the structured,
 * JSON-tree and raw views derived from one payload without copying it, so the
 * viewer can render multi-megabyte bodies without duplicating state.
 */

/** Bodies above this size switch the JSON and raw views to virtual scrolling. */
export const VIRTUALIZE_BYTES = 256 * 1024
/** Message lists above this length virtualize regardless of body size. */
export const VIRTUALIZE_MESSAGES = 60
/** A message at or above this length starts collapsed. */
export const COLLAPSE_MESSAGE_CHARS = 1200

export interface SearchSegment {
  text: string
  match: boolean
}

/**
 * Split text into matched and unmatched segments for highlighting. Matching is
 * a case-insensitive substring scan; an empty query returns the text whole.
 * `maxSegments` bounds the work for very large bodies by stopping the scan.
 */
export function splitSearchSegments(
  text: string,
  query: string,
  maxSegments = 400
): SearchSegment[] {
  const needle = query.trim().toLowerCase()
  if (!needle || !text) return [{ text, match: false }]
  const haystack = text.toLowerCase()
  const segments: SearchSegment[] = []
  let cursor = 0
  while (segments.length < maxSegments) {
    const hit = haystack.indexOf(needle, cursor)
    if (hit < 0) break
    if (hit > cursor) {
      segments.push({ text: text.slice(cursor, hit), match: false })
    }
    segments.push({ text: text.slice(hit, hit + needle.length), match: true })
    cursor = hit + needle.length
  }
  if (cursor < text.length) {
    segments.push({ text: text.slice(cursor), match: false })
  }
  return segments.length ? segments : [{ text, match: false }]
}

/** Count matches for a query so the viewer can show "3 of 12". */
export function countSearchMatches(text: string, query: string): number {
  const needle = query.trim().toLowerCase()
  if (!needle) return 0
  const haystack = text.toLowerCase()
  let count = 0
  let cursor = 0
  for (;;) {
    const hit = haystack.indexOf(needle, cursor)
    if (hit < 0) return count
    count += 1
    cursor = hit + needle.length
  }
}

export type JsonNodeKind =
  | 'object'
  | 'array'
  | 'string'
  | 'number'
  | 'boolean'
  | 'null'

export interface JsonTreeRow {
  /** Stable structural path, for example `messages.0.content`. */
  path: string
  depth: number
  /** Property name, or `[index]` inside arrays, or `$` for the root. */
  label: string
  kind: JsonNodeKind
  /** One-line preview for a scalar or a container summary. */
  preview: string
  /** Whether this row has children to expand. */
  expandable: boolean
  expanded: boolean
  /** Number of direct children, for the expanded summary. */
  childCount: number
}

export function jsonNodeKind(value: unknown): JsonNodeKind {
  if (value === null || value === undefined) return 'null'
  if (Array.isArray(value)) return 'array'
  switch (typeof value) {
    case 'object':
      return 'object'
    case 'string':
      return 'string'
    case 'number':
      return 'number'
    case 'boolean':
      return 'boolean'
    default:
      return 'null'
  }
}

function previewOf(value: unknown, kind: JsonNodeKind, query = ''): string {
  switch (kind) {
    case 'object':
      return `{ ${Object.keys(value as object).length} keys }`
    case 'array':
      return `[ ${(value as unknown[]).length} items ]`
    case 'string': {
      const text = value as string
      const hit = query ? text.toLowerCase().indexOf(query.toLowerCase()) : -1
      const start = hit > 80 ? hit - 40 : 0
      const end = Math.min(
        text.length,
        start + Math.max(120, query.length + 80)
      )
      return `"${start ? '…' : ''}${text.slice(start, end)}${end < text.length ? '…' : ''}"`
    }
    case 'null':
      return 'null'
    default:
      return String(value)
  }
}

/**
 * Flatten a JSON value into the rows the tree view renders. Only expanded
 * containers contribute their children, so a multi-megabyte body renders a
 * bounded number of rows.
 */
export function flattenJsonTree(
  value: unknown,
  expanded: ReadonlySet<string>,
  maxRows = 2000
): JsonTreeRow[] {
  const rows: JsonTreeRow[] = []
  const walk = (node: unknown, path: string, label: string, depth: number) => {
    if (rows.length >= maxRows) return
    const kind = jsonNodeKind(node)
    const expandable = kind === 'object' || kind === 'array'
    let childCount = 0
    if (kind === 'array') {
      childCount = (node as unknown[]).length
    } else if (kind === 'object') {
      childCount = Object.keys(node as object).length
    }
    const isExpanded = expandable && expanded.has(path)
    rows.push({
      path,
      depth,
      label,
      kind,
      preview: previewOf(node, kind),
      expandable,
      expanded: isExpanded,
      childCount,
    })
    if (!isExpanded) return
    if (kind === 'array') {
      const items = node as unknown[]
      for (let index = 0; index < items.length; index++) {
        walk(items[index], `${path}.${index}`, `[${index}]`, depth + 1)
      }
    } else if (kind === 'object') {
      for (const [key, child] of Object.entries(
        node as Record<string, unknown>
      )) {
        walk(child, path ? `${path}.${key}` : key, key, depth + 1)
      }
    }
  }
  walk(value, '', '$', 0)
  return rows
}

/** Search the payload itself, not just expanded rows; retain each hit's ancestors. */
export function searchJsonTree(value: unknown, query: string): JsonTreeRow[] {
  const needle = query.trim().toLowerCase()
  if (!needle) return []
  const visit = (
    node: unknown,
    path: string,
    label: string,
    depth: number
  ): JsonTreeRow[] => {
    const kind = jsonNodeKind(node)
    const expandable = kind === 'object' || kind === 'array'
    const entries = expandable
      ? Object.entries(node as Record<string, unknown>)
      : []
    const children: JsonTreeRow[] = []
    for (const [key, child] of entries) {
      const found = visit(
        child,
        path ? `${path}.${key}` : key,
        kind === 'array' ? `[${key}]` : key,
        depth + 1
      )
      if (children.length < 2000) {
        children.push(...found.slice(0, 2000 - children.length))
      }
    }
    const preview = previewOf(node, kind, needle)
    const scalar = expandable ? '' : String(node)
    if (
      !children.length &&
      !`${label} ${scalar}`.toLowerCase().includes(needle)
    ) {
      return []
    }
    return [
      {
        path,
        depth,
        label,
        kind,
        preview,
        expandable,
        expanded: expandable && children.length > 0,
        childCount: entries.length,
      },
      ...children,
    ]
  }
  return visit(value, '', '$', 0)
}

/** Bounded render rows also split giant single-line strings, preserving the text. */
export function requestTextRows(text: string, query = ''): string[] {
  const rows: string[] = []
  const needle = query.trim().toLowerCase()
  const lower = needle ? text.toLowerCase() : ''
  let start = 0
  let newline = text.indexOf('\n')
  while (start < text.length) {
    let end = Math.min(start + 240, text.length)
    if (newline >= start && newline < end) end = newline + 1
    if (needle && end < text.length) {
      const boundaryStart = Math.max(start, end - needle.length + 1)
      const relativeHit = lower
        .slice(boundaryStart, end + needle.length)
        .indexOf(needle)
      const hit = relativeHit < 0 ? -1 : boundaryStart + relativeHit
      if (hit >= start && hit < end && hit + needle.length > end) {
        end = hit > start ? hit : hit + needle.length
      }
    }
    rows.push(text.slice(start, end))
    start = end
    if (newline >= 0 && start > newline) newline = text.indexOf('\n', start)
  }
  return rows
}

/** Paths a tree view expands on first render: the root and its direct children. */
export function defaultExpandedPaths(value: unknown): Set<string> {
  const expanded = new Set<string>([''])
  const kind = jsonNodeKind(value)
  if (kind === 'object') {
    for (const key of Object.keys(value as object)) expanded.add(key)
  } else if (kind === 'array') {
    for (
      let index = 0;
      index < Math.min(20, (value as unknown[]).length);
      index++
    ) {
      expanded.add(String(index))
    }
  }
  return expanded
}

/** Whether a payload should render through a virtual list. */
export function shouldVirtualize(byteSize: number, itemCount: number): boolean {
  return byteSize >= VIRTUALIZE_BYTES || itemCount >= VIRTUALIZE_MESSAGES
}

export interface RequestContentSummary {
  model?: string
  endpoint?: string
  createdAt?: number
}

export interface RequestSummaryField {
  label: string
  value: string
}

/**
 * Read the few payload fields worth showing in the summary strip. Other
 * protocol fields are left to the structured/JSON views.
 */
export function getRequestSummaryFields(
  payload: unknown
): RequestSummaryField[] {
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
    return []
  }
  const record = payload as Record<string, unknown>
  const fields: RequestSummaryField[] = []
  const push = (label: string, value: unknown) => {
    if (typeof value === 'string' && value.trim()) {
      fields.push({ label, value })
    } else if (typeof value === 'boolean') {
      fields.push({ label, value: String(value) })
    } else if (typeof value === 'number' && Number.isFinite(value)) {
      fields.push({ label, value: String(value) })
    }
  }
  push('Model', record.model)
  push('Stream', record.stream)
  push('Max tokens', record.max_tokens ?? record.max_output_tokens)
  push('Temperature', record.temperature)
  if (Array.isArray(record.messages)) {
    fields.push({ label: 'Messages', value: String(record.messages.length) })
  }
  if (Array.isArray(record.tools)) {
    fields.push({ label: 'Tools', value: String(record.tools.length) })
  }
  return fields
}

/** Serialized size of a payload, used for the virtualization decision. */
export function payloadByteSize(payload: unknown): number {
  if (payload == null) return 0
  const text = typeof payload === 'string' ? payload : JSON.stringify(payload)
  return new TextEncoder().encode(text).byteLength
}

/** A compact role label; an unknown or empty role stays visible as `unknown`. */
export function messageRoleLabel(role: string): string {
  const trimmed = role.trim()
  return trimmed ? trimmed : 'unknown'
}
