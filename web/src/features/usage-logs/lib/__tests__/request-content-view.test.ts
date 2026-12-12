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
import { describe, expect, it } from 'vitest'

import {
  COLLAPSE_MESSAGE_CHARS,
  countSearchMatches,
  defaultExpandedPaths,
  flattenJsonTree,
  getRequestSummaryFields,
  jsonNodeKind,
  messageRoleLabel,
  payloadByteSize,
  shouldVirtualize,
  splitSearchSegments,
} from '../request-content-view'

describe('splitSearchSegments', () => {
  it('returns the whole text when the query is empty', () => {
    expect(splitSearchSegments('hello', '   ')).toEqual([
      { text: 'hello', match: false },
    ])
  })

  it('marks every case-insensitive hit and keeps the original casing', () => {
    expect(splitSearchSegments('Hello HELLO world', 'hello')).toEqual([
      { text: 'Hello', match: true },
      { text: ' ', match: false },
      { text: 'HELLO', match: true },
      { text: ' world', match: false },
    ])
  })

  it('bounds the number of segments for a large body', () => {
    const text = 'x'.repeat(10_000)
    const segments = splitSearchSegments(text, 'x', 5)
    expect(segments.filter((segment) => segment.match)).toHaveLength(5)
  })

  it('survives a query that is absent', () => {
    expect(splitSearchSegments('abc', 'zzz')).toEqual([
      { text: 'abc', match: false },
    ])
  })
})

describe('countSearchMatches', () => {
  it('counts overlapping-length non-overlapping hits', () => {
    expect(countSearchMatches('aaaa', 'aa')).toBe(2)
    expect(countSearchMatches('Error: ERROR', 'error')).toBe(2)
    expect(countSearchMatches('abc', '')).toBe(0)
  })
})

describe('jsonNodeKind', () => {
  it.each([
    [null, 'null'],
    [[], 'array'],
    [{}, 'object'],
    ['s', 'string'],
    [1, 'number'],
    [true, 'boolean'],
  ])('classifies %s as %s', (value, kind) => {
    expect(jsonNodeKind(value)).toBe(kind)
  })
})

describe('flattenJsonTree', () => {
  const payload = {
    model: 'gpt-x',
    messages: [
      { role: 'user', content: 'hi' },
      { role: 'assistant', content: 'hello' },
    ],
    stream: true,
  }

  it('renders only the root until a container is expanded', () => {
    const rows = flattenJsonTree(payload, new Set())
    expect(rows).toHaveLength(1)
    expect(rows[0]).toMatchObject({
      path: '',
      label: '$',
      kind: 'object',
      expandable: true,
      expanded: false,
      childCount: 3,
    })
  })

  it('walks expanded containers with stable paths', () => {
    const rows = flattenJsonTree(
      payload,
      new Set(['', 'messages', 'messages.0'])
    )
    expect(rows.map((row) => row.path)).toEqual([
      '',
      'model',
      'messages',
      'messages.0',
      'messages.0.role',
      'messages.0.content',
      'messages.1',
      'stream',
    ])
    expect(rows.find((row) => row.path === 'messages.0')?.depth).toBe(2)
    expect(rows.find((row) => row.path === 'messages.0.role')?.preview).toBe(
      '"user"'
    )
  })

  it('caps rows so a huge body cannot render unbounded', () => {
    const big = { items: Array.from({ length: 500 }, (_, index) => index) }
    const rows = flattenJsonTree(big, new Set(['', 'items']), 50)
    expect(rows).toHaveLength(50)
  })

  it('summarises arrays and objects by size', () => {
    const rows = flattenJsonTree(payload, new Set(['']))
    const messages = rows.find((row) => row.path === 'messages')
    expect(messages?.preview).toBe('[ 2 items ]')
  })
})

describe('defaultExpandedPaths', () => {
  it('opens the root and its direct children', () => {
    const expanded = defaultExpandedPaths({ a: 1, b: 2 })
    expect(expanded.has('')).toBe(true)
    expect(expanded.has('a')).toBe(true)
    expect(expanded.has('b')).toBe(true)
  })

  it('opens at most the first 20 array items', () => {
    const expanded = defaultExpandedPaths(
      Array.from({ length: 40 }, (_, i) => i)
    )
    expect(expanded.size).toBe(21)
  })
})

describe('shouldVirtualize', () => {
  it('virtualizes large bodies or long message lists', () => {
    expect(shouldVirtualize(1024, 2)).toBe(false)
    expect(shouldVirtualize(2_500_000, 2)).toBe(true)
    expect(shouldVirtualize(1024, 200)).toBe(true)
  })
})

describe('payloadByteSize', () => {
  it('measures the serialized size', () => {
    expect(payloadByteSize({ a: 1 })).toBe(JSON.stringify({ a: 1 }).length)
    expect(payloadByteSize(null)).toBe(0)
  })
})

describe('getRequestSummaryFields', () => {
  it('reads only the scalar fields the summary strip shows', () => {
    expect(
      getRequestSummaryFields({
        model: 'gpt-x',
        stream: true,
        max_tokens: 4096,
        messages: [{ role: 'user' }, { role: 'user' }],
        tools: [{}],
      })
    ).toEqual([
      { label: 'Model', value: 'gpt-x' },
      { label: 'Stream', value: 'true' },
      { label: 'Max tokens', value: '4096' },
      { label: 'Messages', value: '2' },
      { label: 'Tools', value: '1' },
    ])
  })

  it('returns nothing for a non-object payload', () => {
    expect(getRequestSummaryFields('text')).toEqual([])
  })
})

describe('messageRoleLabel', () => {
  it('keeps an unknown role visible', () => {
    expect(messageRoleLabel('')).toBe('unknown')
    expect(messageRoleLabel('  ')).toBe('unknown')
    expect(messageRoleLabel('tool')).toBe('tool')
  })

  it('collapses long messages at the documented threshold', () => {
    expect(COLLAPSE_MESSAGE_CHARS).toBe(1200)
  })
})
