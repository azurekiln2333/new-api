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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterAll, afterEach, describe, expect, test, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zh from '@/i18n/locales/zh.json'
import { useAuthStore } from '@/stores/auth-store'

import type { UsageLog } from '../../data/schema'
import type {
  LogOtherData,
  RequestPluginAdminStep,
  RequestPluginRecordEntry,
} from '../../types'
import { useCommonLogsColumns } from '../columns/common-logs-columns'
import { DetailsDialog } from '../dialogs/details-dialog'

vi.mock('@/lib/lobe-icon', () => ({ getLobeIcon: () => null }))

vi.hoisted(() => {
  vi.stubGlobal('localStorage', {
    getItem: () => null,
    setItem: () => undefined,
    removeItem: () => undefined,
  })
})

afterAll(() => vi.unstubAllGlobals())

const other: LogOtherData = {
  request_plugins: [
    {
      plugin: 'request-redact',
      name: { en: 'Request redaction', zh: '请求脱敏' },
      stage: 'ingress',
      notice: { en: 'Personal data was hidden.', zh: '个人信息已隐去。' },
      changes: [
        {
          op: 'replace',
          path: 'messages[1].content',
          type: 'string',
          length: 132,
        },
        { op: 'add', path: 'temperature', value: 0.5 },
        { op: 'remove', path: 'metadata' },
        { op: 'move', from: 'a.b', path: 'c' },
        { op: 'add', path: 'top_p', value: 0.9, overridden: true },
      ],
      more_changes: 2,
      headers: {
        set: ['x-foo', 'X-Region'],
        remove: ['x-bar'],
        overridden: ['x-region'],
      },
      reasoning_effort: 'high',
      media: [
        {
          index: 0,
          from: { mime: 'image/png', bytes: 1_200_000 },
          to: { mime: 'image/webp', bytes: 800_000 },
          lossless: true,
        },
      ],
      findings: [
        { category: 'email', count: 1 },
        { category: 'passport', count: 2 },
      ],
    },
    {
      plugin: 'request-filter',
      name: 'Request filter',
      stage: 'egress',
      rejected: { code: 'request_filtered' },
    },
    {
      plugin: 'content-moderation',
      name: 'Content moderation',
      stage: 'outbound',
      unchecked: true,
    },
    { truncated: 3 },
  ],
  admin_info: {
    request_plugins: [
      {
        instance: 'rp_aaaa1111',
        name: 'Hide personal data',
        plugin: 'request-redact',
        version: '1.0.0',
        stage: 'ingress',
        duration_ms: 4,
        error_class: 'timeout',
        findings: [{ rule: 'email-rule', category: 'email', count: 1 }],
      },
    ],
  },
}

function makeLog(logOther: LogOtherData = other): UsageLog {
  return {
    id: 1,
    user_id: 1,
    created_at: 1,
    type: 2,
    content: '',
    username: 'user',
    token_name: 'token',
    model_name: 'gpt-test',
    quota: 0,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 1,
    channel_name: 'channel',
    token_id: 1,
    group: 'default',
    ip: '',
    other: JSON.stringify(logOther),
    request_id: 'req-1',
    upstream_request_id: '',
  }
}

const queryClients: QueryClient[] = []
afterEach(() => {
  for (const queryClient of queryClients) queryClient.clear()
  queryClients.length = 0
})

function withClient(children: React.ReactNode) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  queryClient.setQueryData(['status'], {}, { updatedAt: Date.now() + 60_000 })
  queryClients.push(queryClient)
  return (
    <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
  )
}

function renderDetails(isAdmin: boolean) {
  render(
    withClient(
      <DetailsDialog
        log={makeLog()}
        isAdmin={isAdmin}
        isRoot={false}
        open
        onOpenChange={() => undefined}
      />
    )
  )
}

function ModelCell(props: { other?: LogOtherData }) {
  const table = useReactTable({
    data: [makeLog(props.other)],
    columns: useCommonLogsColumns(false, false),
    getCoreRowModel: getCoreRowModel(),
  })
  const cell = table
    .getRowModel()
    .rows[0].getAllCells()
    .find((item) => item.column.id === 'model_name')
  if (!cell) throw new Error('The log list must have a model column')
  return <>{flexRender(cell.column.columnDef.cell, cell.getContext())}</>
}

test.each([true, false])(
  'review verdict and operational failures are visible only to administrators: %s',
  (isAdmin) => {
    const logOther = {
      request_plugins: [
        {
          plugin: 'request-filter',
          name: 'Request filter',
          stage: 'ingress',
          findings: [{ rule: 'keywords', category: 'malware', count: 1 }],
        },
      ],
      admin_info: {
        request_plugins: [
          {
            instance: 'rp_review',
            plugin: 'request-filter',
            stage: 'ingress',
            action: 'continue',
            hit_action: 'observe',
            judgment: 'review_failed',
            released: true,
            findings: [{ rule: 'keywords', category: 'malware', count: 1 }],
            review: {
              model: 'deepseek-v4.1-flash',
              verdict: 'violates',
              category: 'malware',
              failure: 'rate_limited',
            },
          },
        ],
      },
    }
    render(
      withClient(
        <DetailsDialog
          log={makeLog(logOther)}
          isAdmin={isAdmin}
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )
    if (isAdmin) {
      // The matched keyword is shown as recorded, never as a counting word.
      const matched = screen.getAllByText('Matched')[0].parentElement
      expect(matched).toHaveTextContent('Matchedmalware')
      expect(matched).not.toHaveTextContent('Malware × 1')
      expect(screen.queryByText('Malware × 1')).toBeNull()
      // The summary names the failure recorded by the step; the step keeps
      // the stored verdict, the category and the failure reason.
      const verdictRows = screen.getAllByText('Review verdict')
      expect(verdictRows[0].parentElement).toHaveTextContent(
        'Review verdictReview failed'
      )
      expect(verdictRows[1].parentElement).toHaveTextContent(
        'Review verdictAI: Violates'
      )
      expect(
        screen.getAllByText('Review model')[0].parentElement
      ).toHaveTextContent('deepseek-v4.1-flash')
      expect(
        screen.getAllByText('Review failure')[0].parentElement
      ).toHaveTextContent('rate_limited')
      expect(
        screen.getAllByText('Review category')[0].parentElement
      ).toHaveTextContent('Malware')
    } else {
      expect(screen.queryByText('Matched')).toBeNull()
      expect(screen.queryByText('Matched words')).toBeNull()
      expect(screen.queryByText('malware')).toBeNull()
      expect(screen.queryByText('Malware × 1')).toBeNull()
      expect(screen.queryByText('Review model')).toBeNull()
      expect(screen.queryByText('deepseek-v4.1-flash')).toBeNull()
      expect(screen.queryByText('rate_limited')).toBeNull()
    }
  }
)

describe('request processing in the log details', () => {
  test('each plugin shows its stage, notice, changes, headers, effort, media and findings', () => {
    renderDetails(false)

    expect(screen.getByText('Request redaction')).toBeInTheDocument()
    expect(screen.getByText('Before the request is read')).toBeInTheDocument()
    expect(screen.getByText('Personal data was hidden.')).toBeInTheDocument()
    expect(screen.getByText('Rewrite')).toBeInTheDocument()
    expect(screen.getByText('messages[1].content')).toBeInTheDocument()
    expect(screen.getByText('Text, 132 characters')).toBeInTheDocument()
    expect(screen.getByText('temperature')).toBeInTheDocument()
    expect(screen.getByText('0.5')).toBeInTheDocument()
    expect(screen.getByText('metadata')).toBeInTheDocument()
    expect(screen.getByText('a.b → c')).toBeInTheDocument()
    expect(screen.getByText('2 more changes')).toBeInTheDocument()
    expect(screen.getByText('x-foo')).toBeInTheDocument()
    expect(screen.getByText('x-bar')).toBeInTheDocument()
    expect(screen.getByText('High')).toBeInTheDocument()
    expect(
      screen.getByText('Image 1: PNG 1.2 MB → WebP 800 KB (lossless)')
    ).toBeInTheDocument()
    expect(
      screen.getByText('Email address × 1, passport × 2')
    ).toBeInTheDocument()
  })

  test('a refusal reads as blocked with its code, and a cut record says how much is left out', () => {
    renderDetails(false)

    expect(screen.getByText('Request filter')).toBeInTheDocument()
    expect(screen.getByText('Final check')).toBeInTheDocument()
    expect(
      screen.getByText('Blocked (code: request_filtered)')
    ).toBeInTheDocument()
    expect(screen.getByText('3 more steps are not shown')).toBeInTheDocument()
  })

  test('a change or header the channel setting replaced stays listed, muted and marked', () => {
    renderDetails(false)

    const change = screen.getByText('top_p')
    expect(change).toHaveClass('text-muted-foreground')
    expect(screen.getByText('0.9')).toHaveClass('text-muted-foreground')
    expect(change.parentElement).toHaveTextContent(
      'Replaced by the channel setting'
    )
    expect(screen.getByText('temperature')).not.toHaveClass(
      'text-muted-foreground'
    )
    expect(screen.getByText('temperature').parentElement).not.toHaveTextContent(
      'Replaced by the channel setting'
    )

    const header = screen.getByText('X-Region').parentElement
    expect(header).toHaveClass('text-muted-foreground')
    expect(header).toHaveTextContent('Replaced by the channel setting')
    expect(
      screen.getByText('x-foo').closest('.text-muted-foreground')
    ).toBeNull()
    expect(screen.getAllByText('Replaced by the channel setting')).toHaveLength(
      2
    )
  })

  test.each([
    [true, 'shown to admins'],
    [false, 'hidden from other users'],
  ])('the instance steps are %s', (isAdmin) => {
    renderDetails(isAdmin)

    const steps = screen.queryByText('Request processing steps')
    if (!isAdmin) {
      expect(steps).toBeNull()
      expect(screen.queryByText('Hide personal data (rp_aaaa1111)')).toBeNull()
      expect(screen.queryByText('timeout')).toBeNull()
      return
    }
    expect(steps).toBeInTheDocument()
    expect(
      screen.getByText('Hide personal data (rp_aaaa1111)')
    ).toBeInTheDocument()
    expect(screen.getByText('1.0.0')).toBeInTheDocument()
    expect(screen.getByText('4 ms')).toBeInTheDocument()
    expect(screen.getByText('timeout')).toBeInTheDocument()
    expect(screen.getByText('email-rule')).toBeInTheDocument()
  })
})

test('an administrator sees the matched words of an allowed filter hit', () => {
  render(
    withClient(
      <DetailsDialog
        log={makeLog({
          admin_info: {
            request_plugins: [
              {
                instance: 'rp_word1111',
                name: 'Keyword filter',
                plugin: 'request-filter',
                stage: 'ingress',
                action: 'continue',
                hit_action: 'observe',
                findings: [
                  { rule: 'keywords', category: 'secret-word', count: 1 },
                ],
              },
            ],
          },
        })}
        isAdmin
        isRoot={false}
        open
        onOpenChange={() => undefined}
      />
    )
  )

  expect(screen.getByText('Matched').parentElement).toHaveTextContent(
    'Matchedsecret-word'
  )
  expect(screen.getByText('Rules').parentElement).toHaveTextContent(
    'Ruleskeywords'
  )
  // The matched words are not counted a second time as a finding category.
  expect(screen.queryByText('Findings')).toBeNull()
})

test('an administrator sees a non-keyword finding category and count', () => {
  render(
    withClient(
      <DetailsDialog
        log={makeLog({
          admin_info: {
            request_plugins: [
              {
                instance: 'rp_pii1111',
                plugin: 'request-redact',
                stage: 'ingress',
                findings: [
                  { rule: 'email', category: 'email', count: 2 },
                  { rule: 'custom', category: 'custom', count: 1 },
                ],
              },
            ],
          },
        })}
        isAdmin
        isRoot={false}
        open
        onOpenChange={() => undefined}
      />
    )
  )

  expect(screen.getByText('Findings').parentElement).toHaveTextContent(
    'FindingsEmail address × 2, Custom rule × 1'
  )
  expect(screen.getByText('Rules').parentElement).toHaveTextContent(
    'Rulesemail, custom'
  )
  expect(screen.queryByText('Matched')).toBeNull()
})

test.each([
  { words: 'internal use only, Project Falcon', count: 2 },
  { words: 'keywords', count: 1 },
])(
  'a regular user does not see request-filter matched words or rules: $words',
  ({ words, count }) => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            request_plugins: [
              {
                plugin: 'request-filter',
                name: 'Request filter',
                stage: 'ingress',
                rejected: { code: 'request_filtered' },
                findings: [{ rule: 'keywords', category: words, count }],
              },
            ],
          })}
          isAdmin={false}
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    expect(screen.queryByText('Matched')).toBeNull()
    expect(screen.queryByText('Rules')).toBeNull()
    expect(screen.queryByText(words)).toBeNull()
    expect(screen.queryByText('Findings')).toBeNull()
  }
)

test.each([
  {
    plugin: 'request-redact',
    rule: 'name',
    category: 'custom',
    label: 'Custom rule',
  },
  {
    plugin: 'request-redact',
    rule: 'keywords',
    category: 'custom',
    label: 'Custom rule',
  },
  {
    plugin: 'custom-policy',
    rule: 'keywords',
    category: 'passport',
    label: 'passport',
  },
])(
  'a $plugin finding for $rule keeps its $category count and rule',
  ({ plugin, rule, category, label }) => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            request_plugins: [
              {
                plugin,
                stage: 'ingress',
                findings: [
                  { rule: 'email', category: 'email', count: 2 },
                  { rule, category, count: 1 },
                ],
              },
            ],
          })}
          isAdmin={false}
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    expect(screen.getByText('Findings').parentElement).toHaveTextContent(
      `FindingsEmail address × 2, ${label} × 1`
    )
    expect(screen.getByText('Rules').parentElement).toHaveTextContent(
      `Rulesemail, ${rule}`
    )
    expect(screen.queryByText('Matched')).toBeNull()
  }
)

test('a record without findings shows neither the matched words nor the rule', () => {
  render(
    withClient(
      <DetailsDialog
        log={makeLog({
          request_plugins: [
            {
              plugin: 'request-filter',
              name: 'Request filter',
              stage: 'ingress',
              rejected: { code: 'request_filtered' },
            },
          ],
        })}
        isAdmin={false}
        isRoot={false}
        open
        onOpenChange={() => undefined}
      />
    )
  )

  expect(screen.queryByText('Matched')).toBeNull()
  expect(screen.queryByText('Rules')).toBeNull()
  expect(screen.queryByText('Findings')).toBeNull()
})

test('a processed request is marked in the log list and the mark names its plugins', async () => {
  render(withClient(<ModelCell />))

  const marker = screen.getByText('Processed')
  expect(marker).toBeVisible()
  await userEvent.hover(marker)

  expect(
    await screen.findByText(
      'Request processing: Request redaction, Request filter'
    )
  ).toBeInTheDocument()
})

test('a plugin that could not read the request shows as not checked in the details', () => {
  renderDetails(false)

  expect(screen.getByText('Content moderation')).toBeInTheDocument()
  expect(screen.getByText('Not checked')).toBeInTheDocument()
})

test('a request no plugin could read gets no processed mark in the log list', () => {
  render(
    withClient(
      <ModelCell
        other={{
          request_plugins: [
            {
              plugin: 'content-moderation',
              name: 'Content moderation',
              stage: 'ingress',
              unchecked: true,
            },
          ],
        }}
      />
    )
  )

  expect(screen.getByText('gpt-test')).toBeInTheDocument()
  expect(screen.queryByText('Processed')).toBeNull()
})

test('reply checks show their stage, the parts they masked, a stop with its code and an answer they could not read', () => {
  render(
    withClient(
      <DetailsDialog
        log={makeLog({
          request_plugins: [
            {
              plugin: 'request-redact',
              name: 'Reply redaction',
              stage: 'reply',
              masked: 3,
              findings: [{ category: 'email', count: 3 }],
            },
            {
              plugin: 'request-filter',
              name: 'Reply filter',
              stage: 'reply',
              rejected: { code: 'reply_blocked' },
            },
            {
              plugin: 'content-moderation',
              name: 'Reply moderation',
              stage: 'reply',
              unchecked: true,
            },
          ],
        })}
        isAdmin={false}
        isRoot={false}
        open
        onOpenChange={() => undefined}
      />
    )
  )

  expect(screen.getAllByText('Reply check')).toHaveLength(3)
  expect(screen.getByText('Masked parts').parentElement).toHaveTextContent(
    'Masked parts3'
  )
  expect(screen.getByText('Email address × 3')).toBeInTheDocument()
  expect(screen.getByText('Stopped (code: reply_blocked)')).toBeInTheDocument()
  expect(screen.queryByText('Blocked (code: reply_blocked)')).toBeNull()
  expect(screen.getByText('Not checked')).toBeInTheDocument()
})

test('a Realtime session shows its unchecked audio input once and a transcript stop as a stopped reply', () => {
  render(
    withClient(
      <DetailsDialog
        log={makeLog({
          request_plugins: [
            {
              plugin: 'request-filter',
              name: 'Request filter',
              stage: 'ingress',
              unchecked: true,
              audio: true,
            },
            {
              plugin: 'request-redact',
              name: 'Request redaction',
              stage: 'reply',
              rejected: { code: 'masked' },
            },
          ],
        })}
        isAdmin={false}
        isRoot={false}
        open
        onOpenChange={() => undefined}
      />
    )
  )

  expect(screen.getByText('Audio not checked')).toBeInTheDocument()
  expect(screen.queryByText('Not checked')).toBeNull()
  expect(screen.getByText('Stopped (code: masked)')).toBeInTheDocument()
})

function renderAttachments(
  attachments: NonNullable<RequestPluginRecordEntry['attachments']>,
  more?: number
) {
  render(
    withClient(
      <DetailsDialog
        log={makeLog({
          request_plugins: [
            {
              plugin: 'request-redact',
              name: 'Request redaction',
              stage: 'ingress',
              attachments,
              more_attachments: more,
            },
          ],
        })}
        isAdmin={false}
        isRoot={false}
        open
        onOpenChange={() => undefined}
      />
    )
  )
  const lines = screen.getByText('Attachments').nextElementSibling?.children
  if (!lines) throw new Error('The attachments must sit in one row')
  return [...lines].map((line) => line.textContent)
}

test('every attachment of a request is listed in order with how much of it was checked and why one was not', () => {
  const lines = renderAttachments(
    [
      { kind: 'document', mime: 'application/pdf', status: 'truncated' },
      { kind: 'image', mime: 'image/png', status: 'checked' },
      {
        kind: 'document',
        mime: 'text/plain',
        status: 'checked',
        rewritten: true,
      },
      { kind: 'other', mime: '', status: 'unchecked', reason: 'reference' },
      {
        kind: 'document',
        mime: 'application/pdf',
        status: 'unchecked',
        reason: 'no_text',
      },
      { kind: 'video', mime: 'video/mp4', status: 'unchecked', reason: 'busy' },
      {
        kind: 'document',
        mime: 'application/pdf',
        status: 'unchecked',
        reason: 'not_rewritable',
      },
      { kind: 'image', mime: 'image/jpeg', status: 'unchecked' },
    ],
    4
  )

  expect(lines).toEqual([
    'DocumentOnly the first part was checked',
    'ImageChecked',
    'DocumentCheckedContent rewritten',
    'FileNot checkedThe file is not in the request',
    'DocumentNot checkedNo text in the file',
    'VideoNot checkedServer busy',
    'DocumentNot checkedCannot be rewritten',
    'ImageNot checked',
    '4 more attachments',
  ])
  expect(screen.queryByText('application/pdf')).toBeNull()
})

test('a plugin that only lists the files it read shows just those, without numbering them', () => {
  const lines = renderAttachments([
    {
      kind: 'document',
      mime: 'text/plain',
      status: 'checked',
      rewritten: true,
    },
  ])

  expect(lines).toEqual(['DocumentCheckedContent rewritten'])
  expect(screen.queryByText(/Attachment \d/)).toBeNull()
})

test.each([
  [false, 'checked', 'gets no processed mark'],
  [true, 'rewritten', 'is marked processed'],
])(
  'a request whose plugin only read its attachments, one of them %s, %s',
  (rewritten) => {
    render(
      withClient(
        <ModelCell
          other={{
            request_plugins: [
              {
                plugin: 'request-redact',
                name: 'Request redaction',
                stage: 'ingress',
                attachments: [
                  {
                    kind: 'document',
                    mime: 'text/plain',
                    status: 'checked',
                    rewritten,
                  },
                  { kind: 'image', mime: 'image/png', status: 'unchecked' },
                ],
              },
            ],
          }}
        />
      )
    )

    expect(screen.getByText('gpt-test')).toBeInTheDocument()
    if (rewritten) expect(screen.getByText('Processed')).toBeVisible()
    else expect(screen.queryByText('Processed')).toBeNull()
  }
)

/** Renders the administrator detail steps with the real locale bundles. */
async function renderStepsWithI18n(steps: RequestPluginAdminStep[]) {
  const i18n = createInstance()
  await i18n.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en, zhCN: zh, zhTW, fr, ja, ru, vi: viLocale },
    interpolation: { escapeValue: false },
    initAsync: false,
  })
  render(
    <I18nextProvider i18n={i18n}>
      {withClient(
        <DetailsDialog
          log={makeLog({ admin_info: { request_plugins: steps } })}
          isAdmin
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )}
    </I18nextProvider>
  )
  return i18n
}

describe('D9 detail boundary and overflow', () => {
  test('a step without findings shows no matched words or count', async () => {
    await renderStepsWithI18n([
      {
        instance: 'rp_reject',
        plugin: 'request-filter',
        stage: 'ingress',
        action: 'reject',
        rule: 'blocked-rule',
      },
    ])

    expect(screen.getByText('Rules').parentElement).toHaveTextContent(
      'Rulesblocked-rule'
    )
    expect(screen.queryByText('Matched')).toBeNull()
    expect(screen.queryByText('Findings')).toBeNull()
  })

  test('an empty finding category is neither a match nor a count', async () => {
    await renderStepsWithI18n([
      {
        instance: 'rp_empty',
        plugin: 'request-filter',
        stage: 'ingress',
        findings: [
          { rule: 'keywords', category: '', count: 1 },
          { rule: 'email', category: '', count: 2 },
        ],
      },
    ])

    // Never render a dangling "× N" for a finding the relay recorded without
    // a category, and never turn it into an empty matched-words line.
    expect(screen.queryByText('Matched')).toBeNull()
    expect(screen.queryByText('Findings')).toBeNull()
    expect(screen.queryByText(/×/)).toBeNull()
  })

  test('a zero count is stated instead of being dropped', async () => {
    await renderStepsWithI18n([
      {
        instance: 'rp_zero',
        plugin: 'request-redact',
        stage: 'ingress',
        findings: [{ rule: 'email', category: 'email', count: 0 }],
      },
    ])

    expect(screen.getByText('Findings').parentElement).toHaveTextContent(
      'FindingsEmail address × 0'
    )
  })

  test('a large finding list keeps every category and count', async () => {
    const findings = [
      { rule: 'email', category: 'email', count: 1200 },
      { rule: 'phone', category: 'phone', count: 3400 },
      { rule: 'id_card', category: 'id_card', count: 56 },
      { rule: 'bank_card', category: 'bank_card', count: 7 },
      { rule: 'api_key', category: 'api_key', count: 12 },
      { rule: 'ipv4', category: 'ipv4', count: 98 },
      { rule: 'custom', category: 'custom', count: 1 },
      { rule: 'unknown-rule', category: 'unknown_category', count: 3 },
    ]
    await renderStepsWithI18n([
      {
        instance: 'rp_many',
        plugin: 'request-redact',
        stage: 'ingress',
        findings,
      },
    ])

    const value = screen.getByText('Findings').parentElement?.textContent ?? ''
    expect(value).toContain('Email address × 1,200')
    expect(value).toContain('Phone number × 3,400')
    expect(value).toContain('ID card number × 56')
    expect(value).toContain('Bank card number × 7')
    expect(value).toContain('API key × 12')
    expect(value).toContain('IP address × 98')
    expect(value).toContain('Custom rule × 1')
    // An unknown category is shown as recorded instead of being dropped.
    expect(value).toContain('unknown_category × 3')
    // The count is never truncated with an ellipsis by the formatter itself.
    expect(value).not.toContain('…')
  })

  test('a long unbroken finding stays complete and wraps inside its detail value', async () => {
    const words = `内部规则${'long-unbroken-keyword'.repeat(32)}`
    await renderStepsWithI18n([
      {
        instance: 'rp_words',
        plugin: 'request-filter',
        stage: 'ingress',
        hit_action: 'observe',
        judgment: 'review_passed',
        released: true,
        review: { model: 'gpt-judge', verdict: 'allowed' },
        findings: [{ rule: 'keywords', category: words, count: 1 }],
      },
      {
        instance: 'rp_words_too',
        plugin: 'request-filter',
        stage: 'ingress',
        hit_action: 'observe',
        findings: [{ rule: 'keywords', category: words, count: 1 }],
      },
    ])

    // The summary row above the steps repeats the word as a Badge; the step
    // rows list it in a Matched row, and each must wrap it without truncation.
    const badges = screen.getAllByText(words, { exact: true })
    expect(badges.length).toBeGreaterThan(1)
    const matchedRows = screen
      .getAllByText('Matched')
      .map((label) => label.nextElementSibling)
      .filter((row): row is HTMLElement => row != null)
    expect(matchedRows).toHaveLength(2)
    for (const row of matchedRows) {
      expect(row).toHaveTextContent(words)
      expect(row).toHaveClass('min-w-0', 'break-all')
    }
    expect(screen.queryByText('Findings')).toBeNull()
  })

  test('duplicate keywords collapse to one matched word', async () => {
    await renderStepsWithI18n([
      {
        instance: 'rp_dupe',
        plugin: 'request-filter',
        stage: 'ingress',
        findings: [
          { rule: 'keywords', category: 'same-word', count: 1 },
          { rule: 'keywords', category: 'same-word', count: 3 },
        ],
      },
    ])

    expect(screen.getByText('Matched').parentElement).toHaveTextContent(
      'Matchedsame-word'
    )
  })
})

describe('D9 detail locale regression', () => {
  const step: RequestPluginAdminStep[] = [
    {
      instance: 'rp_locale',
      plugin: 'request-filter',
      stage: 'ingress',
      findings: [
        { rule: 'keywords', category: 'private-word', count: 1 },
        { rule: 'email', category: 'email', count: 1500 },
      ],
    },
  ]

  test.each([
    {
      language: 'en',
      rules: 'Rules',
      matched: 'Matched',
      findings: 'Findings',
      email: 'Email address',
      count: '1,500',
    },
    {
      language: 'zhCN',
      rules: '规则',
      matched: '已命中',
      findings: '命中',
      email: '邮箱',
      count: '1,500',
    },
    {
      language: 'zhTW',
      rules: '規則',
      matched: '已命中',
      findings: '命中',
      email: '電郵地址',
      count: '1,500',
    },
    {
      language: 'fr',
      rules: 'Règles',
      matched: 'Correspondant',
      findings: 'Détections',
      email: 'Adresse e-mail',
      count: '1\u202f500',
    },
    {
      language: 'ja',
      rules: 'ルール',
      matched: '一致',
      findings: '検出',
      email: 'メールアドレス',
      count: '1,500',
    },
    {
      language: 'ru',
      rules: 'Правила',
      matched: 'Совпадение',
      findings: 'Срабатывания',
      email: 'Адрес эл. почты',
      count: '1\u00a0500',
    },
    {
      language: 'vi',
      rules: 'Quy tắc',
      matched: 'Đã khớp',
      findings: 'Phát hiện',
      email: 'Địa chỉ email',
      count: '1.500',
    },
  ])(
    'labels the matched words and the finding count in $language',
    async ({ language, rules, matched, findings, email, count }) => {
      const i18n = await renderStepsWithI18n(step)
      await act(() => i18n.changeLanguage(language))

      // Labels are translated; the configured word itself is evidence and is
      // shown exactly as recorded.
      expect(screen.getByText(matched).parentElement).toHaveTextContent(
        `${matched}private-word`
      )
      expect(screen.getByText(findings).parentElement?.textContent).toContain(
        `${findings}${email} × ${count}`
      )
      // The matched word is evidence of the keyword rule, never part of the
      // numeric findings line, and the rule IDs stay untranslated.
      expect(screen.getByText(rules).parentElement).toHaveTextContent(
        `${rules}keywords, email`
      )
    }
  )

  test('an unknown interface language keeps the English labels', async () => {
    const i18n = await renderStepsWithI18n(step)
    await act(() => i18n.changeLanguage('not-a-language'))

    expect(screen.getByText('Matched').parentElement).toHaveTextContent(
      'Matchedprivate-word'
    )
    expect(screen.getByText('Findings').parentElement).toHaveTextContent(
      'FindingsEmail address × 1,500'
    )
  })
})

describe('log audit status and AI review display', () => {
  function AdminModelCell(props: { other?: LogOtherData; admin?: boolean }) {
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: props.admin === false ? 'user' : 'root',
      role: props.admin === false ? 1 : 100,
    })
    const table = useReactTable({
      data: [makeLog(props.other)],
      columns: useCommonLogsColumns(props.admin !== false, false),
      getCoreRowModel: getCoreRowModel(),
    })
    const cell = table
      .getRowModel()
      .rows[0].getAllCells()
      .find((item) => item.column.id === 'model_name')
    if (!cell) throw new Error('The log list must have a model column')
    return <>{flexRender(cell.column.columnDef.cell, cell.getContext())}</>
  }

  afterEach(() => {
    useAuthStore.getState().auth.reset()
  })

  const reviewStep = (
    review: NonNullable<RequestPluginAdminStep['review']>,
    extra: Partial<RequestPluginAdminStep> = {}
  ): RequestPluginAdminStep => ({
    instance: 'rp_review',
    plugin: 'request-filter',
    stage: 'ingress',
    // A review step in the stored format carries its instance, plugin and
    // stage: the audit helper only judges request-filter steps.
    ...extra,
    review,
  })

  test('a blocked request shows one danger badge in the administrator list', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                {
                  instance: 'rp_reject',
                  plugin: 'request-filter',
                  stage: 'ingress',
                  hit_action: 'reject',
                  findings: [
                    { rule: 'keywords', category: 'forbidden-term', count: 1 },
                  ],
                },
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('Blocked')).toBeVisible()
    expect(screen.queryByText('Suspect hit')).toBeNull()
    // The blocked badge is not a processed badge: nothing rewrote the request.
    expect(screen.queryByText('Processed')).toBeNull()
    expect(screen.queryByText('forbidden-term')).toBeNull()
  })

  test('a keyword hit the rule let through shows a suspect hit and no processed mark', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            request_plugins: [
              {
                plugin: 'request-filter',
                name: 'Request filter',
                stage: 'ingress',
                findings: [
                  { rule: 'keywords', category: 'forbidden-term', count: 1 },
                ],
              },
            ],
            admin_info: {
              request_plugins: [
                {
                  instance: 'rp_observe',
                  plugin: 'request-filter',
                  stage: 'ingress',
                  hit_action: 'observe',
                  findings: [
                    { rule: 'keywords', category: 'forbidden-term', count: 1 },
                  ],
                },
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('Suspect hit')).toBeVisible()
    // A keyword hit that was let through did not rewrite the request.
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('an allowed review the relay released shows AI Allowed and no suspect hit', async () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  { model: 'gpt-judge', verdict: 'allowed', policy: 'allow' },
                  {
                    action: 'continue',
                    hit_action: 'observe',
                    judgment: 'review_passed',
                    released: true,
                  }
                ),
              ],
            },
          }}
        />
      )
    )

    const badge = screen.getByText('AI: Allowed')
    expect(badge).toBeVisible()
    // A passed review is no suspect hit; the request was let through safely.
    expect(screen.queryByText('Suspect hit')).toBeNull()
    // Allowed is a review outcome: it is not "Processed" besides.
    expect(screen.queryByText('Processed')).toBeNull()
    await userEvent.hover(badge)
    expect(
      await screen.findByText(
        'Request review: request-filter · gpt-judge · Allowed'
      )
    ).toBeInTheDocument()
  })

  test('an allowed review beside a real rule hit keeps the real suspect hit', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  { model: 'gpt-judge', verdict: 'allowed', policy: 'allow' },
                  {
                    hit_action: 'observe',
                    judgment: 'review_passed',
                    released: true,
                  }
                ),
                {
                  instance: 'rp_release',
                  plugin: 'request-filter',
                  stage: 'ingress',
                  hit_action: 'observe',
                  findings: [
                    { rule: 'keywords', category: 'forbidden-term', count: 1 },
                  ],
                },
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('AI: Allowed')).toBeVisible()
    expect(screen.getByText('Suspect hit')).toBeVisible()
  })

  test('a violating review shows a danger AI badge and a suspect hit when let through', async () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  {
                    model: 'gpt-judge',
                    verdict: 'violates',
                    category: 'malware',
                    policy: 'allow',
                  },
                  {
                    hit_action: 'observe',
                    judgment: 'confirmed',
                    released: true,
                  }
                ),
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('AI: Violates')).toBeVisible()
    expect(screen.getByText('Suspect hit')).toBeVisible()
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('a released failed review shows AI Review failed and no suspect hit', async () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  {
                    model: 'gpt-judge',
                    failure: 'rate_limited',
                    policy: 'allow',
                  },
                  {
                    hit_action: 'observe',
                    judgment: 'review_failed',
                    released: true,
                  }
                ),
              ],
            },
          }}
        />
      )
    )

    const badge = screen.getByText('AI: Review failed')
    expect(badge).toBeVisible()
    expect(screen.queryByText('AI: Allowed')).toBeNull()
    expect(screen.queryByText('AI: Violates')).toBeNull()
    expect(screen.queryByText('Suspect hit')).toBeNull()
    expect(screen.queryByText('Processed')).toBeNull()
    await userEvent.hover(badge)
    expect(
      await screen.findByText(
        'Request review: request-filter · gpt-judge · Review failed'
      )
    ).toBeInTheDocument()
  })

  test('a failed review beside a real rule hit keeps the real suspect hit', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  {
                    model: 'gpt-judge',
                    failure: 'rate_limited',
                    policy: 'allow',
                  },
                  {
                    hit_action: 'observe',
                    judgment: 'review_failed',
                    released: true,
                  }
                ),
                {
                  instance: 'rp_release',
                  plugin: 'request-filter',
                  stage: 'ingress',
                  hit_action: 'observe',
                  findings: [
                    { rule: 'keywords', category: 'forbidden-term', count: 1 },
                  ],
                },
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('AI: Review failed')).toBeVisible()
    expect(screen.getByText('Suspect hit')).toBeVisible()
  })

  test('a failed review that blocked the request shows Blocked and no suspect hit', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  {
                    model: 'gpt-judge',
                    failure: 'timeout',
                    policy: 'reject',
                  },
                  {
                    hit_action: 'reject',
                    judgment: 'review_failed',
                    released: false,
                  }
                ),
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('Blocked')).toBeVisible()
    expect(screen.getByText('AI: Review failed')).toBeVisible()
    expect(screen.queryByText('Suspect hit')).toBeNull()
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('a keyword hit let through with a review pass is a suspect hit beside AI Allowed', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  { model: 'gpt-judge', verdict: 'allowed', policy: 'allow' },
                  {
                    action: 'continue',
                    hit_action: 'observe',
                    judgment: 'review_passed',
                    released: true,
                    findings: [
                      {
                        rule: 'keywords',
                        category: 'forbidden-term',
                        count: 1,
                      },
                    ],
                  }
                ),
              ],
            },
          }}
        />
      )
    )

    // The keyword hit was reviewed and passed, but a keyword hit is still a
    // suspect hit on its own.
    expect(screen.getByText('AI: Allowed')).toBeVisible()
    expect(screen.getByText('Suspect hit')).toBeVisible()
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('a keyword hit let through with a review failure is a suspect hit beside AI Review failed', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  { model: 'gpt-judge', failure: 'timeout', policy: 'allow' },
                  {
                    action: 'continue',
                    hit_action: 'observe',
                    judgment: 'review_failed',
                    released: true,
                    findings: [
                      {
                        rule: 'keywords',
                        category: 'forbidden-term',
                        count: 1,
                      },
                    ],
                  }
                ),
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('AI: Review failed')).toBeVisible()
    expect(screen.getByText('Suspect hit')).toBeVisible()
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('a confirmed violating review that was rejected shows the block and the verdict', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  {
                    model: 'gpt-judge',
                    verdict: 'violates',
                    category: 'malware',
                    policy: 'reject',
                  },
                  {
                    action: 'reject',
                    hit_action: 'reject',
                    judgment: 'confirmed',
                    released: false,
                  }
                ),
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('Blocked')).toBeVisible()
    expect(screen.getByText('AI: Violates')).toBeVisible()
    expect(screen.queryByText('Suspect hit')).toBeNull()
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('a regular user never sees the audit badges or the AI review verdict', () => {
    // A regular user's payload has no admin_info (the server strips it). Even
    // if a row rendered one, the list marker must not expose the verdict.
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  {
                    model: 'gpt-judge',
                    verdict: 'violates',
                    category: 'malware',
                    policy: 'reject',
                  },
                  { hit_action: 'reject', judgment: 'confirmed' }
                ),
              ],
            },
          }}
          admin={false}
        />
      )
    )

    for (const privateText of [
      'Blocked',
      'Suspect hit',
      'Processed',
      'AI: Violates',
      'AI: Allowed',
      'AI: Review failed',
      'gpt-judge',
    ]) {
      expect(screen.queryByText(privateText)).toBeNull()
    }
    // The list never shows the matched word, whatever the row renders.
    expect(document.body.textContent).not.toMatch(
      /forbidden-term|malware|gpt-judge|AI:/
    )
  })

  test.each([
    { verdict: 'violates', label: 'Violates' },
    { verdict: 'allowed', label: 'Allowed' },
  ])(
    'the detail summary words the $verdict verdict as $label',
    ({ verdict, label }) => {
      const reviewing = reviewStep(
        {
          model: 'gpt-judge',
          verdict,
          category: verdict === 'violates' ? 'malware' : 'none',
          policy: verdict === 'violates' ? 'reject' : 'allow',
        },
        verdict === 'violates'
          ? { hit_action: 'reject', judgment: 'confirmed' }
          : { hit_action: 'observe', judgment: 'review_passed', released: true }
      )
      render(
        withClient(
          <DetailsDialog
            log={makeLog({
              admin_info: {
                request_plugins: [reviewing],
              },
            })}
            isAdmin
            isRoot={false}
            open
            onOpenChange={() => undefined}
          />
        )
      )

      expect(
        screen.getByText('Security review and prohibited words')
      ).toBeVisible()
      expect(
        screen.getAllByText('Review verdict')[0].parentElement
      ).toHaveTextContent(label)
      // The summary row is the first Review verdict row (the step rows follow).
      expect(screen.getAllByText(label)[0]).toBeVisible()
      expect(
        screen.getAllByText('Review model')[0].parentElement
      ).toHaveTextContent('gpt-judge')
      if (verdict === 'violates') {
        expect(
          screen.getAllByText('Review category')[0].parentElement
        ).toHaveTextContent('Malware')
      } else {
        // `none` is not a meaningful category for an allowed verdict.
        expect(screen.queryByText('Review category')).toBeNull()
      }
    }
  )

  test('a detail summary never shows an unknown verdict as a blank line', () => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            admin_info: {
              request_plugins: [
                reviewStep({ model: 'gpt-judge', verdict: 'custom-verdict' }),
              ],
            },
          })}
          isAdmin
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    expect(
      screen.getAllByText('Review verdict')[0].parentElement
    ).toHaveTextContent('custom-verdict')
  })

  test('the detail summary shows the review policy, truncated input and reused result', () => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            admin_info: {
              request_plugins: [
                reviewStep(
                  {
                    model: 'gpt-judge',
                    verdict: 'violates',
                    category: 'malware',
                    policy: 'allow',
                    truncated: true,
                    reused: true,
                  },
                  {
                    judgment: 'confirmed',
                    released: true,
                    hit_action: 'observe',
                  }
                ),
              ],
            },
          })}
          isAdmin
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    expect(screen.getByText('Audit verdict').parentElement).toHaveTextContent(
      'Audit verdictSuspect hit'
    )
    expect(screen.getByText('Handling').parentElement).toHaveTextContent(
      'Released'
    )
    expect(
      screen.getAllByText('Review policy')[0].parentElement
    ).toHaveTextContent('Review policyAllow')
    expect(
      screen.getAllByText('Truncated review input').length
    ).toBeGreaterThan(0)
    expect(screen.getAllByText('Reused review result').length).toBeGreaterThan(
      0
    )
  })

  test('a keyword hit lists the matched words and rule in the detail summary', () => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            admin_info: {
              request_plugins: [
                {
                  instance: 'rp_kw',
                  plugin: 'request-filter',
                  stage: 'ingress',
                  rule: 'no-secrets',
                  hit_action: 'reject',
                  findings: [
                    {
                      rule: 'keywords',
                      category: 'forbidden-term, second-term',
                      count: 2,
                    },
                  ],
                },
              ],
            },
          })}
          isAdmin
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    expect(screen.getByText('Matched words').parentElement).toHaveTextContent(
      'forbidden-term, second-term'
    )
    expect(screen.getByText('Matched rule').parentElement).toHaveTextContent(
      'Matched ruleno-secrets'
    )
    expect(screen.getByText('Audit verdict').parentElement).toHaveTextContent(
      'Audit verdictBlocked'
    )
  })

  test('a detail summary is never rendered for a regular user', () => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            admin_info: {
              request_plugins: [
                reviewStep(
                  {
                    model: 'gpt-judge',
                    verdict: 'violates',
                    category: 'malware',
                    policy: 'reject',
                  },
                  { hit_action: 'reject', judgment: 'confirmed' }
                ),
              ],
            },
          })}
          isAdmin={false}
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    expect(
      screen.queryByText('Security review and prohibited words')
    ).toBeNull()
    expect(screen.queryByText('Audit verdict')).toBeNull()
    expect(screen.queryByText('gpt-judge')).toBeNull()
    expect(screen.queryByText('violates')).toBeNull()
    expect(screen.queryByText('Malware')).toBeNull()
  })

  test('a released review failure is a review outcome, never not recorded and never blocked', () => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            admin_info: {
              request_plugins: [
                reviewStep(
                  { model: 'gpt-judge', failure: 'timeout', policy: 'allow' },
                  {
                    action: 'continue',
                    hit_action: 'observe',
                    judgment: 'review_failed',
                    released: true,
                  }
                ),
              ],
            },
          })}
          isAdmin
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    // The summary and the stored step both state the failure.
    const verdictRows = screen.getAllByText('Review verdict')
    expect(verdictRows.length).toBe(2)
    for (const row of verdictRows) {
      expect(row.parentElement).toHaveTextContent('Review failed')
    }
    const auditVerdict = screen.getByText('Audit verdict').parentElement
    expect(auditVerdict).toHaveTextContent('Audit verdictReview failed')
    expect(auditVerdict).not.toHaveTextContent('Blocked')
    expect(screen.getByText('Handling').parentElement).toHaveTextContent(
      'Released'
    )
  })

  test('a legacy released review failure without released is not reported as blocked', () => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            admin_info: {
              request_plugins: [
                reviewStep(
                  { model: 'gpt-judge', failure: 'timeout', policy: 'allow' },
                  { action: 'continue', hit_action: 'observe' }
                ),
              ],
            },
          })}
          isAdmin
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    const auditVerdict = screen.getByText('Audit verdict').parentElement
    expect(auditVerdict).toHaveTextContent('Audit verdictReview failed')
    expect(auditVerdict).not.toHaveTextContent('Blocked')
    expect(
      screen.getAllByText('Review verdict')[0].parentElement
    ).toHaveTextContent('Review failed')
    expect(screen.getByText('Handling').parentElement).toHaveTextContent(
      'Released'
    )
  })

  test('an invalid verdict is a review failure in the detail summary too', () => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            admin_info: {
              request_plugins: [
                reviewStep(
                  {
                    model: 'gpt-judge',
                    failure: 'invalid_verdict',
                    policy: 'allow',
                  },
                  {
                    action: 'continue',
                    hit_action: 'observe',
                    judgment: 'invalid_verdict',
                    released: true,
                  }
                ),
              ],
            },
          })}
          isAdmin
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    const auditVerdict = screen.getByText('Audit verdict').parentElement
    expect(auditVerdict).toHaveTextContent('Audit verdictReview failed')
    expect(auditVerdict).not.toHaveTextContent('Blocked')
    expect(
      screen.getAllByText('Review verdict')[0].parentElement
    ).toHaveTextContent('Review failed')
    expect(screen.getByText('Handling').parentElement).toHaveTextContent(
      'Released'
    )
  })

  test('a released failed review lists the failure in the administrator list instead of Blocked', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  { model: 'gpt-judge', failure: 'timeout', policy: 'allow' },
                  {
                    action: 'continue',
                    hit_action: 'observe',
                    judgment: 'review_failed',
                    released: true,
                  }
                ),
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('AI: Review failed')).toBeVisible()
    expect(screen.queryByText('Blocked')).toBeNull()
    expect(screen.queryByText('Suspect hit')).toBeNull()
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('a legacy keyword hit let through without hit_action stays a suspect hit, not blocked', () => {
    const legacy = {
      instance: 'rp_legacy',
      plugin: 'request-filter',
      stage: 'ingress',
      action: 'continue',
      findings: [{ rule: 'keywords', category: 'forbidden-term', count: 1 }],
    }
    render(
      withClient(
        <AdminModelCell
          other={{
            request_plugins: [
              {
                plugin: 'request-filter',
                name: 'Request filter',
                stage: 'ingress',
                findings: [
                  { rule: 'keywords', category: 'forbidden-term', count: 1 },
                ],
              },
            ],
            admin_info: { request_plugins: [legacy] },
          }}
        />
      )
    )

    expect(screen.getByText('Suspect hit')).toBeVisible()
    expect(screen.queryByText('Blocked')).toBeNull()
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('a reply check stopped without hit_action reads as blocked', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                {
                  instance: 'rp_reply',
                  plugin: 'request-filter',
                  stage: 'reply',
                  action: 'stop',
                  findings: [
                    { rule: 'keywords', category: 'forbidden-term', count: 1 },
                  ],
                },
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('Blocked')).toBeVisible()
    expect(screen.queryByText('Suspect hit')).toBeNull()
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('a legacy request-filter reject without hit_action reads as blocked, not suspect', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                {
                  instance: 'rp_old_reject',
                  plugin: 'request-filter',
                  stage: 'ingress',
                  action: 'reject',
                },
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('Blocked')).toBeVisible()
    expect(screen.queryByText('Suspect hit')).toBeNull()
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('a reply check stopped without a review is never reported as suspect', () => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            admin_info: {
              request_plugins: [
                {
                  instance: 'rp_reply',
                  plugin: 'request-filter',
                  stage: 'reply',
                  action: 'stop',
                },
              ],
            },
          })}
          isAdmin
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    expect(screen.getByText('Audit verdict').parentElement).toHaveTextContent(
      'Audit verdictBlocked'
    )
  })

  test('another plugin rejection stays in the raw steps and out of the audit summary', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                {
                  instance: 'rp_filter',
                  plugin: 'request-filter',
                  stage: 'ingress',
                  action: 'continue',
                  effects: 1,
                },
                {
                  instance: 'rp_other',
                  plugin: 'content-moderation',
                  stage: 'ingress',
                  action: 'reject',
                  judgment: 'confirmed',
                  review: { model: 'm', verdict: 'violates' },
                },
              ],
            },
          }}
        />
      )
    )

    // Another plugin's rejection is never a request-filter audit hit.
    expect(screen.queryByText('Suspect hit')).toBeNull()
    expect(screen.queryByText('Blocked')).toBeNull()
    expect(screen.queryByText('AI: Violates')).toBeNull()
    expect(screen.getByText('Processed')).toBeVisible()
  })

  test('another plugin rejection is listed raw in the details without an audit summary', () => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            admin_info: {
              request_plugins: [
                {
                  instance: 'rp_other',
                  plugin: 'content-moderation',
                  stage: 'ingress',
                  action: 'reject',
                  judgment: 'confirmed',
                  review: { model: 'm', verdict: 'violates' },
                },
              ],
            },
          })}
          isAdmin
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    expect(
      screen.queryByText('Security review and prohibited words')
    ).toBeNull()
    expect(screen.queryByText('Audit verdict')).toBeNull()
    // The raw step is still listed for administrators.
    expect(screen.getAllByText('content-moderation').length).toBeGreaterThan(0)
    expect(screen.getByText('Review verdict').parentElement).toHaveTextContent(
      'violates'
    )
  })

  test('a reply check stopped without hit_action is listed with its matched words', () => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            admin_info: {
              request_plugins: [
                {
                  instance: 'rp_reply',
                  plugin: 'request-filter',
                  stage: 'reply',
                  action: 'stop',
                  findings: [
                    { rule: 'keywords', category: 'forbidden-term', count: 1 },
                  ],
                },
              ],
            },
          })}
          isAdmin
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    expect(screen.getByText('Audit verdict').parentElement).toHaveTextContent(
      'Audit verdictBlocked'
    )
    expect(screen.getByText('Matched words').parentElement).toHaveTextContent(
      'forbidden-term'
    )
  })

  test('an unreviewed observe hit still reads as a suspect hit', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                {
                  instance: 'rp_observe',
                  plugin: 'request-filter',
                  stage: 'ingress',
                  action: 'continue',
                  hit_action: 'observe',
                  findings: [
                    { rule: 'keywords', category: 'forbidden-term', count: 1 },
                  ],
                },
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('Suspect hit')).toBeVisible()
    expect(screen.queryByText('Blocked')).toBeNull()
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('an unknown verdict is shown in the list with the localized verdict', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep({ model: 'gpt-judge', verdict: 'custom-verdict' }),
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('AI: custom-verdict')).toBeVisible()
    expect(screen.queryByText('AI: {{verdict}}')).toBeNull()
    expect(screen.queryByText('Processed')).toBeNull()
  })

  test('an unknown verdict without a failure keeps its raw value in the list and details', () => {
    render(
      withClient(
        <DetailsDialog
          log={makeLog({
            admin_info: {
              request_plugins: [
                reviewStep({
                  model: 'gpt-judge',
                  verdict: 'custom-verdict',
                  policy: 'allow',
                }),
              ],
            },
          })}
          isAdmin
          isRoot={false}
          open
          onOpenChange={() => undefined}
        />
      )
    )

    // An enum this build does not know is shown raw, never as a failure.
    expect(
      screen.getAllByText('Review verdict')[0].parentElement
    ).toHaveTextContent('custom-verdict')
    expect(screen.queryByText('Review failed')).toBeNull()
    expect(screen.getByText('Audit verdict').parentElement).toHaveTextContent(
      'Audit verdictSuspect hit'
    )
    expect(screen.getByText('Handling').parentElement).toHaveTextContent(
      'Released'
    )
  })

  test('a custom verdict without a failure keeps its raw value in the list', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep({
                  model: 'gpt-judge',
                  verdict: 'custom-verdict',
                  policy: 'allow',
                }),
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('AI: custom-verdict')).toBeVisible()
    expect(screen.queryByText('AI: Review failed')).toBeNull()
    expect(screen.queryByText('AI: {{verdict}}')).toBeNull()
    expect(screen.getByText('Suspect hit')).toBeVisible()
  })

  test('a legacy released failed review without released or judgment reads as released failure', () => {
    render(
      withClient(
        <AdminModelCell
          other={{
            admin_info: {
              request_plugins: [
                reviewStep(
                  { model: 'gpt-judge', failure: 'timeout' },
                  { action: 'continue' }
                ),
              ],
            },
          }}
        />
      )
    )

    expect(screen.getByText('AI: Review failed')).toBeVisible()
    expect(screen.getByText('Review failed')).toBeVisible()
    expect(screen.queryByText('Blocked')).toBeNull()
    expect(screen.queryByText('Suspect hit')).toBeNull()
    expect(screen.queryByText('Processed')).toBeNull()
  })
})
