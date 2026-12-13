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
import { useVirtualizer } from '@tanstack/react-virtual'
import {
  ChevronDown,
  ChevronRight,
  Code,
  FileJson,
  ListTree,
  Search,
} from 'lucide-react'
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { toIntlLocale } from '@/i18n/languages'
import { downloadBlob } from '@/lib/download'
import { formatBytes, formatTimestamp } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  getRequestContentFields,
  getRequestContentMessages,
  type RequestContentMessage,
} from '../../lib/request-content'
import {
  COLLAPSE_MESSAGE_CHARS,
  countSearchMatches,
  defaultExpandedPaths,
  flattenJsonTree,
  getRequestSummaryFields,
  messageRoleLabel,
  payloadByteSize,
  requestTextRows,
  searchJsonTree,
  shouldVirtualize,
  splitSearchSegments,
  type RequestContentSummary,
} from '../../lib/request-content-view'

type ViewMode = 'structured' | 'tree' | 'raw'

interface RequestContentViewerProps {
  payload: unknown
  rawText?: string
  rawBytes?: ArrayBuffer
  rawOnly?: boolean
  capturedBytes?: number
  truncated?: boolean
  query: string
  onQueryChange: (value: string) => void
  summary?: RequestContentSummary
}

/** One payload, three independent views; giant strings also use bounded rows. */
export function RequestContentViewer(props: RequestContentViewerProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [mode, setMode] = useState<ViewMode>('structured')
  const fields = useMemo(
    () => getRequestContentFields(props.payload),
    [props.payload]
  )
  const messages = useMemo(() => {
    const field = fields.find((entry) =>
      ['messages', 'input', 'contents'].includes(entry.name)
    )
    return field ? getRequestContentMessages(field.value) : []
  }, [fields])
  const rawText = useMemo(
    () => props.rawText ?? JSON.stringify(props.payload, null, 2) ?? '',
    [props.payload, props.rawText]
  )
  const bytes = useMemo(
    () =>
      props.rawText == null
        ? payloadByteSize(props.payload)
        : new TextEncoder().encode(props.rawText).byteLength,
    [props.payload, props.rawText]
  )
  const virtual = shouldVirtualize(bytes, messages.length)
  const structuredMessages = props.rawOnly ? [] : messages
  const summary = useMemo(
    () => getRequestSummaryFields(props.payload),
    [props.payload]
  )
  return (
    <div className='min-w-0 space-y-2'>
      <div className='flex min-w-0 flex-wrap items-center gap-2'>
        <div
          role='group'
          aria-label={t('View mode')}
          className='bg-muted inline-flex items-center gap-0.5 rounded-md p-0.5'
        >
          <ViewButton
            active={mode === 'structured'}
            onClick={() => setMode('structured')}
            icon={<ListTree className='size-3.5' />}
            label={t('Messages')}
          />
          <ViewButton
            active={mode === 'tree'}
            onClick={() => setMode('tree')}
            icon={<FileJson className='size-3.5' />}
            label={t('JSON tree')}
          />
          <ViewButton
            active={mode === 'raw'}
            onClick={() => setMode('raw')}
            icon={<Code className='size-3.5' />}
            label={t('Raw')}
          />
        </div>
        <div className='relative min-w-32 flex-1'>
          <Search
            aria-hidden='true'
            className='text-muted-foreground pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2'
          />
          <Input
            aria-label={t('Search in request')}
            autoComplete='off'
            className='h-8 pl-7 text-sm'
            placeholder={t('Search in request')}
            value={props.query}
            onChange={(event) => props.onQueryChange(event.target.value)}
          />
        </div>
        <CopyButton
          value={rawText}
          variant='outline'
          size='sm'
          tooltip={t('Copy whole request')}
          aria-label={t('Copy whole request')}
        />
        {props.rawBytes && (
          <Button
            type='button'
            variant='outline'
            size='sm'
            onClick={() => {
              if (!props.rawBytes) return
              downloadBlob(
                'request.bin',
                new Blob([props.rawBytes], { type: 'application/octet-stream' })
              )
            }}
          >
            {t('Download')}
          </Button>
        )}
      </div>
      <p className='text-muted-foreground flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-xs tabular-nums'>
        {summary.map((field) => (
          <span
            key={field.label}
            className='inline-flex min-w-0 items-baseline gap-1'
          >
            <span>{t(field.label)}:</span>
            <span className='text-foreground break-all'>{field.value}</span>
          </span>
        ))}
        {props.summary?.model &&
          !summary.some((field) => field.label === 'Model') && (
            <span>
              {t('Model')}: {props.summary.model}
            </span>
          )}
        {props.summary?.endpoint && (
          <span className='break-all'>
            {t('Endpoint')}: {props.summary.endpoint}
          </span>
        )}
        {props.summary?.createdAt != null && (
          <span>
            {t('Time')}: {formatTimestamp(props.summary.createdAt)}
          </span>
        )}
        <span>
          {t('Payload size')}: {formatBytes(bytes, locale)}
        </span>
        {props.capturedBytes != null && props.capturedBytes !== bytes && (
          <span>
            {t('Stored size')}: {formatBytes(props.capturedBytes, locale)}
          </span>
        )}
        {props.truncated && (
          <span className='text-amber-600 dark:text-amber-400'>
            {t('Truncated to the configured limit')}
          </span>
        )}
      </p>
      {mode === 'tree' && !props.rawOnly && (
        <JsonTreeView key='tree' payload={props.payload} query={props.query} />
      )}
      {mode === 'tree' && props.rawOnly && (
        <RawJsonView text={rawText} query={props.query} virtual={virtual} />
      )}
      {mode === 'raw' && (
        <RawJsonView text={rawText} query={props.query} virtual={virtual} />
      )}
      {mode === 'structured' && props.rawOnly && (
        <RawJsonView text={rawText} query={props.query} virtual={virtual} />
      )}
      {mode === 'structured' &&
        !props.rawOnly &&
        (structuredMessages.length ? (
          <MessageList
            messages={structuredMessages}
            query={props.query}
            virtual={virtual}
          />
        ) : (
          <div className='space-y-2'>
            {fields.map((field) => (
              <section key={field.name} className='min-w-0 space-y-1'>
                <h4 className='text-muted-foreground text-xs font-medium'>
                  {t(field.label)}
                </h4>
                {typeof field.value === 'string' ? (
                  <RawJsonView
                    text={field.value}
                    query={props.query}
                    virtual={shouldVirtualize(payloadByteSize(field.value), 0)}
                  />
                ) : (
                  <JsonTreeView payload={field.value} query={props.query} />
                )}
              </section>
            ))}
            {!fields.length && (
              <JsonTreeView payload={props.payload} query={props.query} />
            )}
          </div>
        ))}
    </div>
  )
}

function ViewButton(props: {
  active: boolean
  onClick: () => void
  icon: ReactNode
  label: string
}) {
  return (
    <Button
      type='button'
      variant={props.active ? 'secondary' : 'ghost'}
      size='sm'
      className='h-7 gap-1 px-2 text-xs'
      aria-pressed={props.active}
      onClick={props.onClick}
    >
      {props.icon}
      {props.label}
    </Button>
  )
}

function Highlighted(props: { text: string; query: string }) {
  if (!props.query.trim()) return props.text
  let offset = 0
  return (
    <>
      {splitSearchSegments(props.text, props.query).map((segment) => {
        const key = offset
        offset += segment.text.length
        return segment.match ? (
          <mark
            key={key}
            className='rounded-sm bg-amber-200 text-inherit dark:bg-amber-500/40'
          >
            {segment.text}
          </mark>
        ) : (
          <span key={key}>{segment.text}</span>
        )
      })}
    </>
  )
}

function MessageList(props: {
  messages: RequestContentMessage[]
  query: string
  virtual: boolean
}) {
  const { t } = useTranslation()
  const matches = useMemo(() => {
    const needle = props.query.trim().toLowerCase()
    if (!needle) return props.messages
    return props.messages.filter((message) =>
      `${message.role} ${message.text} ${JSON.stringify(message.structure)}`
        .toLowerCase()
        .includes(needle)
    )
  }, [props.messages, props.query])
  const parentRef = useRef<HTMLDivElement>(null)
  const virtualizer = useVirtualizer({
    count: matches.length,
    getScrollElement: () => parentRef.current,
    estimateSize: () => 140,
    overscan: 6,
    enabled: props.virtual,
  })
  useEffect(() => {
    if (props.virtual && matches.length) virtualizer.scrollToOffset(0)
  }, [matches, props.virtual, virtualizer])
  const header = (
    <p className='text-muted-foreground text-xs' role='status'>
      {props.query.trim()
        ? t('{{count}} of {{total}} messages match', {
            count: matches.length,
            total: props.messages.length,
          })
        : t('{{count}} messages', { count: props.messages.length })}
    </p>
  )
  if (!matches.length) {
    return (
      <div className='space-y-1'>
        {header}
        <p className='text-muted-foreground rounded border border-dashed p-3 text-xs'>
          {t('No message matches the search')}
        </p>
      </div>
    )
  }
  if (!props.virtual) {
    return (
      <div className='space-y-1.5'>
        {header}
        {matches.map((message) => (
          <MessageItem
            key={message.index}
            message={message}
            query={props.query}
          />
        ))}
      </div>
    )
  }
  return (
    <div className='space-y-1'>
      {header}
      <div
        ref={parentRef}
        className='h-[min(60vh,32rem)] overflow-y-auto rounded border'
      >
        <div
          className='relative w-full'
          style={{ height: `${virtualizer.getTotalSize()}px` }}
        >
          {virtualizer.getVirtualItems().map((item) => (
            <div
              key={matches[item.index].index}
              ref={virtualizer.measureElement}
              data-index={item.index}
              className='absolute inset-x-0 top-0 min-w-0 p-1'
              style={{ transform: `translateY(${item.start}px)` }}
            >
              <MessageItem message={matches[item.index]} query={props.query} />
            </div>
          ))}
        </div>
      </div>
    </div>
  )
}

function MessageItem(props: { message: RequestContentMessage; query: string }) {
  const { t } = useTranslation()
  const long =
    props.message.text.length >= COLLAPSE_MESSAGE_CHARS ||
    payloadByteSize(props.message.structure) >= COLLAPSE_MESSAGE_CHARS
  const [open, setOpen] = useState(!long)
  const needle = props.query.trim()
  const hit = needle
    ? props.message.text.toLowerCase().indexOf(needle.toLowerCase())
    : -1
  return (
    <div className='bg-background min-w-0 rounded border p-2'>
      <div className='flex items-center gap-1.5'>
        <span className='bg-muted text-foreground rounded px-1.5 py-0.5 font-mono text-[11px]'>
          {messageRoleLabel(props.message.role)}
        </span>
        <span className='text-muted-foreground text-[11px]'>
          #{props.message.index}
        </span>
        {long && (
          <Button
            type='button'
            variant='ghost'
            size='sm'
            className='text-muted-foreground h-6 gap-0.5 px-1 text-[11px]'
            aria-expanded={open}
            onClick={() => setOpen((value) => !value)}
          >
            {open ? (
              <ChevronDown className='size-3' />
            ) : (
              <ChevronRight className='size-3' />
            )}
            {open ? t('Collapse') : t('Expand')}
          </Button>
        )}
        <CopyButton
          value={
            props.message.text ||
            JSON.stringify(props.message.structure, null, 2)
          }
          variant='ghost'
          size='sm'
          className='ms-auto h-6'
          tooltip={t('Copy message')}
          aria-label={t('Copy message')}
        />
      </div>
      {!open && hit >= 0 && (
        <p className='mt-1 text-xs break-all'>
          <Highlighted
            text={`…${props.message.text.slice(Math.max(0, hit - 60), hit + needle.length + 100)}…`}
            query={needle}
          />
        </p>
      )}
      {open &&
        props.message.text &&
        (shouldVirtualize(payloadByteSize(props.message.text), 0) ? (
          <RawJsonView text={props.message.text} query={props.query} virtual />
        ) : (
          <p className='mt-1 text-xs leading-relaxed wrap-break-word whitespace-pre-wrap'>
            <Highlighted text={props.message.text} query={props.query} />
          </p>
        ))}
      {open && props.message.structure != null && (
        <JsonTreeView payload={props.message.structure} query={props.query} />
      )}
    </div>
  )
}

function JsonTreeView(props: { payload: unknown; query: string }) {
  const { t } = useTranslation()
  const [expanded, setExpanded] = useState<Set<string>>(() =>
    defaultExpandedPaths(props.payload)
  )
  const parentRef = useRef<HTMLDivElement>(null)
  const searching = !!props.query.trim()
  const rows = useMemo(
    () =>
      searching
        ? searchJsonTree(props.payload, props.query)
        : flattenJsonTree(props.payload, expanded),
    [props.payload, props.query, expanded, searching]
  )
  const virtual = rows.length > 60
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => parentRef.current,
    estimateSize: () => 26,
    overscan: 8,
    enabled: virtual,
  })
  useEffect(() => {
    if (!searching) return
    if (virtual) {
      virtualizer.scrollToOffset(0)
    } else {
      parentRef.current
        ?.querySelector('mark')
        ?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
    }
  }, [rows, searching, virtual, virtualizer])
  const visible = virtual
    ? virtualizer
        .getVirtualItems()
        .map((item) => ({ index: item.index, start: item.start }))
    : rows.map((_, index) => ({ index, start: 0 }))
  return (
    <div
      ref={parentRef}
      aria-label={t('JSON tree')}
      className={cn(
        'overflow-auto rounded border p-1.5',
        virtual ? 'h-[min(60vh,32rem)]' : 'max-h-[min(60vh,32rem)]'
      )}
    >
      <ul
        className='relative font-mono text-[11px]'
        style={
          virtual ? { height: `${virtualizer.getTotalSize()}px` } : undefined
        }
      >
        {visible.map((item) => {
          const row = rows[item.index]
          return (
            <li
              key={row.path}
              data-index={item.index}
              ref={virtual ? virtualizer.measureElement : undefined}
              className={cn(
                'flex min-w-0 items-start gap-1 py-0.5',
                virtual && 'absolute inset-x-0 top-0'
              )}
              style={{
                paddingInlineStart: `${Math.min(row.depth, 10) * 12}px`,
                transform: virtual ? `translateY(${item.start}px)` : undefined,
              }}
            >
              {row.expandable ? (
                <Button
                  type='button'
                  variant='ghost'
                  size='icon'
                  className='text-muted-foreground mt-0.5 size-3.5 shrink-0 p-0'
                  disabled={searching}
                  aria-label={
                    row.expanded
                      ? t('Collapse {{name}}', { name: row.label })
                      : t('Expand {{name}}', { name: row.label })
                  }
                  aria-expanded={row.expanded}
                  onClick={() =>
                    setExpanded((previous) => {
                      const next = new Set(previous)
                      if (next.has(row.path)) next.delete(row.path)
                      else next.add(row.path)
                      return next
                    })
                  }
                >
                  {row.expanded ? (
                    <ChevronDown className='size-3' />
                  ) : (
                    <ChevronRight className='size-3' />
                  )}
                </Button>
              ) : (
                <span className='inline-block size-3.5 shrink-0' />
              )}
              <span className='text-chart-1 shrink-0'>
                <Highlighted text={row.label} query={props.query} />
              </span>
              <span className='text-muted-foreground shrink-0'>:</span>
              <span
                className={cn(
                  'min-w-0 break-all',
                  row.kind === 'string' && 'text-chart-2',
                  row.kind === 'number' && 'text-chart-3',
                  row.kind === 'boolean' && 'text-chart-4'
                )}
              >
                <Highlighted text={row.preview} query={props.query} />
              </span>
            </li>
          )
        })}
      </ul>
      {!rows.length && (
        <p role='status' className='text-muted-foreground p-2 text-xs'>
          {t('No field matches the search')}
        </p>
      )}
    </div>
  )
}

function RawJsonView(props: { text: string; query: string; virtual: boolean }) {
  const { t } = useTranslation()
  const rows = useMemo(
    () => requestTextRows(props.text, props.query),
    [props.text, props.query]
  )
  const matches = useMemo(
    () => countSearchMatches(props.text, props.query),
    [props.text, props.query]
  )
  const firstHit = useMemo(() => {
    const needle = props.query.trim().toLowerCase()
    return needle
      ? rows.findIndex((row) => row.toLowerCase().includes(needle))
      : -1
  }, [rows, props.query])
  const parentRef = useRef<HTMLDivElement>(null)
  const virtualizer = useVirtualizer({
    count: rows.length,
    getScrollElement: () => parentRef.current,
    estimateSize: () => 32,
    overscan: 6,
    enabled: props.virtual,
  })
  useEffect(() => {
    if (firstHit < 0) return
    if (props.virtual) {
      virtualizer.scrollToIndex(firstHit, { align: 'start' })
    } else {
      parentRef.current
        ?.querySelector('mark')
        ?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
    }
  }, [firstHit, props.query, props.virtual, virtualizer])
  return (
    <div className='min-w-0 space-y-1'>
      {props.query.trim() && (
        <p role='status' className='text-muted-foreground text-xs'>
          {matches
            ? t('{{count}} matches in the raw request', { count: matches })
            : t('No match in the raw request')}
        </p>
      )}
      <div
        ref={parentRef}
        aria-label={t('Raw request')}
        className={cn(
          'bg-muted/30 min-w-0 overflow-auto rounded border p-2 font-mono text-[11px]',
          props.virtual ? 'h-[min(60vh,32rem)]' : 'max-h-[min(60vh,32rem)]'
        )}
      >
        {props.virtual ? (
          <div
            className='relative w-full'
            style={{ height: `${virtualizer.getTotalSize()}px` }}
          >
            {virtualizer.getVirtualItems().map((item) => (
              <div
                key={item.index}
                ref={virtualizer.measureElement}
                data-index={item.index}
                className='absolute inset-x-0 top-0 break-all whitespace-pre-wrap'
                style={{ transform: `translateY(${item.start}px)` }}
              >
                <Highlighted text={rows[item.index]} query={props.query} />
              </div>
            ))}
          </div>
        ) : (
          <pre className='break-all whitespace-pre-wrap'>
            <Highlighted text={props.text} query={props.query} />
          </pre>
        )}
      </div>
    </div>
  )
}
