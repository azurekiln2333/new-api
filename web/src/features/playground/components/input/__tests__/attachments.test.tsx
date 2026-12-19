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
import {
  act,
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { FileUIPart } from 'ai'
import { type ComponentProps, useState } from 'react'
import { toast } from 'sonner'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import {
  PromptInput,
  PromptInputAttachment,
  PromptInputAttachments,
  PromptInputSubmit,
  PromptInputTextarea,
  type PromptInputProps,
} from '@/components/ai-elements/prompt-input'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { DEFAULT_CONFIG, DEFAULT_PARAMETER_ENABLED } from '../../../constants'
import { useChatHandler } from '../../../hooks/use-chat-handler'
import { usePlaygroundConversation } from '../../../hooks/use-playground-conversation'
import {
  ATTACHMENT_ACCEPT,
  ATTACHMENT_IDLE_MS,
  ATTACHMENT_LIMIT_ERROR,
  ATTACHMENT_MEMORY_ERROR,
  ATTACHMENT_UNAVAILABLE,
  AttachmentActionsContext,
  retainAttachments,
  resolveAttachment,
  useAttachmentDraft,
  validateDraftCapacity,
} from '../../../lib/input/playground-attachments'
import { buildChatCompletionPayload } from '../../../lib/streaming/payload-builder'
import type {
  ChatCompletionRequest,
  Message,
  PlaygroundConfig,
} from '../../../types'
import { PlaygroundMessageContent } from '../../message/playground-message-content'
import { PlaygroundInput } from '../playground-input'

type PlaygroundInputProps = ComponentProps<typeof PlaygroundInput>

const originalAuth = useAuthStore.getState().auth
let blobs: Map<string, Blob>
let revoke: ReturnType<typeof vi.fn>

beforeEach(() => {
  useAuthStore
    .getState()
    .auth.setUser({ id: 101, username: 'attachments', role: 1 })
  blobs = new Map()
  vi.stubGlobal(
    'URL',
    class extends URL {
      static createObjectURL(blob: Blob | MediaSource) {
        if (!(blob instanceof Blob)) throw new Error('Expected a Blob')
        const url = `blob:attachment-${blobs.size}`
        blobs.set(url, blob)
        return url
      }
      static revokeObjectURL = vi.fn()
    }
  )
  revoke = vi.mocked(URL.revokeObjectURL)
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => ({
      ok: true,
      blob: async () => blobs.get(url),
    }))
  )
})

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.setUser(null)
  useAuthStore.setState({ auth: originalAuth })
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function Composer(props: Omit<PromptInputProps, 'children'>) {
  return (
    <PromptInput {...props}>
      <PromptInputAttachments>
        {(file) => <PromptInputAttachment data={file} />}
      </PromptInputAttachments>
      <PromptInputTextarea aria-label='Message' />
      <PromptInputSubmit />
    </PromptInput>
  )
}

function imageFile(name = 'image.png'): File {
  return new File(['image'], name, { type: 'image/png' })
}

function getComposerForm(textarea: HTMLElement): HTMLFormElement {
  const form = textarea.closest('form')
  if (!form) throw new Error('Expected a composer form')
  return form
}

function ConversationComposer(
  props: {
    config?: PlaygroundConfig
    onConfigChange?: PlaygroundInputProps['onConfigChange']
  } = {}
) {
  const [messages, updateMessages] = useState<Message[]>([])
  const [config, setConfig] = useState(
    props.config ?? { ...DEFAULT_CONFIG, model: 'model', stream: false }
  )
  const chat = useChatHandler({
    config,
    parameterEnabled: DEFAULT_PARAMETER_ENABLED,
    onMessageUpdate: updateMessages,
  })
  const conversation = usePlaygroundConversation({
    messages,
    updateMessages,
    sendChat: chat.sendChat,
    conversationId: 'chat',
  })
  const handleConfigChange: PlaygroundInputProps['onConfigChange'] = <
    K extends keyof PlaygroundConfig,
  >(
    key: K,
    value: PlaygroundConfig[K]
  ) => {
    setConfig((current) => ({ ...current, [key]: value }))
    props.onConfigChange?.(key, value)
  }
  return (
    <PlaygroundInput
      config={config}
      messages={messages}
      getSendHistory={conversation.getSendHistory}
      onSubmit={conversation.handleSendMessage}
      disabled={chat.isGenerating}
      models={[{ label: 'model', value: 'model' }]}
      modelValue='model'
      onModelChange={vi.fn()}
      groups={[{ label: 'default', value: 'default', ratio: 1 }]}
      groupValue='default'
      onGroupChange={vi.fn()}
      onConfigChange={handleConfigChange}
      onParameterEnabledChange={vi.fn()}
      parameterEnabled={DEFAULT_PARAMETER_ENABLED}
    />
  )
}

test('picker, actual form drop and paste share allowlist, disabled state and live preview lifetime', async () => {
  const user = userEvent.setup({ applyAccept: false })
  const onError = vi.fn()
  const props = {
    accept: ATTACHMENT_ACCEPT,
    multiple: true,
    maxFiles: 4,
    maxFileSize: 10,
    maxTotalFileSize: 15,
    onError,
    onSubmit: vi.fn(),
  }
  const { rerender, unmount } = render(<Composer {...props} />)
  const input = screen.getByLabelText('Upload files')
  await user.upload(input, imageFile('first.png'))
  const first = screen.getByAltText('first.png')
  const firstUrl = first.getAttribute('src')
  const textarea = screen.getByRole('textbox', { name: 'Message' })
  const form = getComposerForm(textarea)
  fireEvent.drop(form, {
    dataTransfer: { types: ['Files'], files: [imageFile('second.png')] },
  })
  expect(screen.getByAltText('second.png')).toBeInTheDocument()
  expect(first).toHaveAttribute('src', firstUrl)
  expect(revoke).not.toHaveBeenCalledWith(firstUrl)
  fireEvent.paste(textarea, {
    clipboardData: {
      items: [
        {
          kind: 'file',
          getAsFile: () =>
            new File(['doc'], 'notes.txt', { type: 'text/plain' }),
        },
      ],
    },
  })
  expect(screen.getByText('notes.txt')).toBeInTheDocument()
  await user.upload(
    input,
    new File(['x'], 'unsafe.svg', { type: 'image/svg+xml' })
  )
  expect(onError).toHaveBeenLastCalledWith(
    expect.objectContaining({ code: 'accept' })
  )
  expect(screen.queryByText('unsafe.svg')).not.toBeInTheDocument()
  fireEvent.drop(form, {
    dataTransfer: {
      types: ['Files'],
      files: [
        new File(['too big for total'], 'extra.txt', { type: 'text/plain' }),
      ],
    },
  })
  expect(onError).toHaveBeenLastCalledWith(
    expect.objectContaining({ code: 'max_file_size' })
  )
  rerender(<Composer {...props} disabled />)
  fireEvent.drop(form, {
    dataTransfer: { types: ['Files'], files: [imageFile('disabled.png')] },
  })
  fireEvent.paste(textarea, {
    clipboardData: {
      items: [{ kind: 'file', getAsFile: () => imageFile('disabled.png') }],
    },
  })
  expect(screen.queryByText('disabled.png')).not.toBeInTheDocument()
  unmount()
  expect(revoke).toHaveBeenCalledWith(firstUrl)
})

test('a rejected send and conversion failure keep text and attachments; only accepted submit clears them', async () => {
  const user = userEvent.setup()
  const onSubmit = vi
    .fn()
    .mockResolvedValueOnce(false)
    .mockResolvedValueOnce(true)
  const onError = vi.fn()
  render(
    <Composer
      accept={ATTACHMENT_ACCEPT}
      onSubmit={onSubmit}
      onError={onError}
    />
  )
  await user.type(
    screen.getByRole('textbox', { name: 'Message' }),
    'Draft text'
  )
  await user.upload(screen.getByLabelText('Upload files'), imageFile())
  vi.mocked(fetch).mockRejectedValueOnce(new Error('unreadable'))
  await user.click(screen.getByRole('button', { name: 'Submit' }))
  await waitFor(() =>
    expect(onError).toHaveBeenCalledWith(
      expect.objectContaining({ code: 'conversion' })
    )
  )
  expect(onSubmit).not.toHaveBeenCalled()
  expect(screen.getByRole('textbox', { name: 'Message' })).toHaveValue(
    'Draft text'
  )
  expect(screen.getByAltText('image.png')).toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Submit' }))
  await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
  await waitFor(() =>
    expect(screen.getByRole('textbox', { name: 'Message' })).toBeEnabled()
  )
  expect(screen.getByRole('textbox', { name: 'Message' })).toHaveValue(
    'Draft text'
  )
  expect(screen.getByAltText('image.png')).toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Submit' }))
  await waitFor(() =>
    expect(screen.queryByAltText('image.png')).not.toBeInTheDocument()
  )
  expect(screen.getByRole('textbox', { name: 'Message' })).toHaveValue('')
})

test('a rejected pending submit restarts the draft idle expiry', async () => {
  vi.useFakeTimers()
  vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (
    this: FileReader
  ) {
    Object.defineProperty(this, 'result', {
      configurable: true,
      value: 'data:image/png;base64,aW1hZ2U=',
    })
    this.dispatchEvent(new ProgressEvent('load'))
  })
  let notifySubmitStarted: () => void = () => {}
  const submitStarted = new Promise<void>((resolve) => {
    notifySubmitStarted = resolve
  })
  let finish: (accepted: boolean) => void = () => {}
  const onSubmit = vi.fn(() => {
    notifySubmitStarted()
    return new Promise<boolean>((resolve) => {
      finish = resolve
    })
  })
  const onError = vi.fn()
  render(
    <Composer
      accept={ATTACHMENT_ACCEPT}
      attachmentIdleMs={ATTACHMENT_IDLE_MS}
      onSubmit={onSubmit}
      onError={onError}
    />
  )
  fireEvent.change(screen.getByLabelText('Upload files'), {
    target: { files: [imageFile()] },
  })
  act(() => {
    vi.advanceTimersByTime(ATTACHMENT_IDLE_MS - 1000)
  })
  await act(async () => {
    fireEvent.submit(
      getComposerForm(screen.getByRole('textbox', { name: 'Message' }))
    )
    await submitStarted
  })
  expect(onSubmit).toHaveBeenCalledTimes(1)
  act(() => {
    vi.advanceTimersByTime(ATTACHMENT_IDLE_MS)
  })
  expect(screen.getByAltText('image.png')).toBeInTheDocument()
  await act(async () => finish(false))
  act(() => {
    vi.advanceTimersByTime(ATTACHMENT_IDLE_MS - 1)
  })
  expect(screen.getByAltText('image.png')).toBeInTheDocument()
  act(() => {
    vi.advanceTimersByTime(1)
  })
  expect(screen.queryByAltText('image.png')).not.toBeInTheDocument()
  expect(onError).toHaveBeenCalledWith(
    expect.objectContaining({ code: 'expired' })
  )
})

test('expired history does not revoke still-live composer previews when another file is added', () => {
  vi.useFakeTimers()
  const historical = retainAttachments([
    {
      type: 'file',
      mediaType: 'image/png',
      filename: 'old.png',
      url: 'data:image/png;base64,aW1hZ2U=',
    },
  ])
  const { unmount } = render(
    <Composer
      accept={ATTACHMENT_ACCEPT}
      multiple
      attachmentIdleMs={ATTACHMENT_IDLE_MS}
      onSubmit={() => false}
    />
  )
  act(() => {
    vi.advanceTimersByTime(ATTACHMENT_IDLE_MS - 1000)
  })
  const input = screen.getByLabelText('Upload files')
  fireEvent.change(input, { target: { files: [imageFile('live.png')] } })
  const liveUrl = screen.getByAltText('live.png').getAttribute('src')
  act(() => {
    vi.advanceTimersByTime(1000)
  })
  expect(() =>
    buildChatCompletionPayload(
      [
        {
          key: 'old',
          from: 'user',
          versions: [{ id: 'old', content: 'old', attachments: historical }],
        },
      ],
      DEFAULT_CONFIG,
      DEFAULT_PARAMETER_ENABLED
    )
  ).toThrow(ATTACHMENT_UNAVAILABLE)
  fireEvent.drop(
    getComposerForm(screen.getByRole('textbox', { name: 'Message' })),
    { dataTransfer: { types: ['Files'], files: [imageFile('second.png')] } }
  )
  expect(screen.getByAltText('live.png')).toHaveAttribute('src', liveUrl)
  expect(revoke).not.toHaveBeenCalledWith(liveUrl)
  unmount()
})

test('expired draft blocks text-only replay until the user explicitly removes the lost attachments', async () => {
  vi.useFakeTimers()
  const onSubmit = vi.fn().mockResolvedValue(true)
  render(
    <PlaygroundInput
      config={DEFAULT_CONFIG}
      onSubmit={onSubmit}
      models={[{ label: 'model', value: 'model' }]}
      modelValue='model'
      onModelChange={vi.fn()}
      groups={[{ label: 'default', value: 'default', ratio: 1 }]}
      groupValue='default'
      onGroupChange={vi.fn()}
      onConfigChange={vi.fn()}
      onParameterEnabledChange={vi.fn()}
      parameterEnabled={DEFAULT_PARAMETER_ENABLED}
    />
  )
  const textarea = screen.getByPlaceholderText('Ask anything')
  fireEvent.change(textarea, { target: { value: 'Keep text' } })
  fireEvent.change(screen.getByLabelText('Upload files'), {
    target: { files: [imageFile()] },
  })
  act(() => {
    vi.advanceTimersByTime(ATTACHMENT_IDLE_MS)
  })
  expect(screen.getByRole('alert')).toHaveTextContent(
    'Draft attachments expired'
  )
  fireEvent.submit(getComposerForm(textarea))
  expect(onSubmit).not.toHaveBeenCalled()
  fireEvent.click(
    screen.getByRole('button', { name: 'Remove expired attachments' })
  )
  await act(async () => {
    fireEvent.submit(getComposerForm(textarea))
  })
  expect(onSubmit).toHaveBeenCalledWith('Keep text', [])
})

test('lost historical descriptors show reselect/remove and regeneration never omits their missing media', async () => {
  const message: Message = {
    key: 'lost',
    from: 'user',
    versions: [
      {
        id: 'lost',
        content: 'Question',
        attachments: [
          {
            id: 'missing',
            filename: 'notes.pdf',
            mediaType: 'application/pdf',
            size: 4,
          },
        ],
      },
    ],
  }
  const sendChat = vi.fn().mockResolvedValue(true)
  const { result } = renderHook(() => {
    const [messages, updateMessages] = useState([message])
    return usePlaygroundConversation({ messages, updateMessages, sendChat })
  })
  act(() => result.current.handleRegenerateMessage(message))
  expect(sendChat).not.toHaveBeenCalled()
  const remove = vi.fn()
  render(
    <AttachmentActionsContext.Provider
      value={{ replace: vi.fn(() => true), remove }}
    >
      <PlaygroundMessageContent
        message={message}
        versionContent='Question'
        alignment='right'
        actions={null}
      />
    </AttachmentActionsContext.Provider>
  )
  expect(screen.getByRole('alert')).toHaveTextContent(ATTACHMENT_UNAVAILABLE)
  expect(
    screen.getByRole('button', { name: 'Reselect attachments' })
  ).toBeEnabled()
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Remove attachment' }))
  expect(remove).toHaveBeenCalledWith('lost', 'missing')
})

test('rejected conversation sends keep media and explicit retry sends exactly one attachment occurrence', async () => {
  const file: FileUIPart & { id: string } = {
    id: 'draft',
    type: 'file',
    mediaType: 'text/plain',
    filename: 'notes.txt',
    url: 'data:text/plain;base64,bm90ZXM=',
  }
  const sendChat = vi
    .fn()
    .mockResolvedValueOnce(false)
    .mockResolvedValueOnce(true)
  const { result } = renderHook(() => {
    const [messages, updateMessages] = useState<Message[]>([])
    return usePlaygroundConversation({
      messages,
      updateMessages,
      sendChat,
      conversationId: 'chat',
    })
  })
  await act(async () => {
    expect(await result.current.handleSendMessage('Question', [file])).toBe(
      false
    )
  })
  await act(async () => {
    expect(await result.current.handleSendMessage('Question', [file])).toBe(
      true
    )
  })
  const resent = sendChat.mock.calls[1][0] as Message[]
  expect(resent.filter((message) => message.from === 'user')).toHaveLength(1)
  const payload = buildChatCompletionPayload(
    resent,
    DEFAULT_CONFIG,
    DEFAULT_PARAMETER_ENABLED
  )
  expect(payload.messages[0].content).toEqual([
    { type: 'text', text: 'Question' },
    { type: 'file', file: { filename: 'notes.txt', file_data: file.url } },
  ])
})

test.each([
  'changed text',
  'removed attachment',
  'replaced attachment',
] as const)(
  'a rejected three-file composer send retries with %s without resending the rejected pair',
  async (change) => {
    const user = userEvent.setup()
    const post = vi
      .spyOn(api, 'post')
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValue({
        data: {
          id: 'reply',
          object: 'chat.completion',
          created: 1,
          model: 'model',
          choices: [
            {
              index: 0,
              message: { role: 'assistant', content: 'answer' },
              finish_reason: 'stop',
            },
          ],
        },
      })
    render(<ConversationComposer />)
    const textarea = screen.getByPlaceholderText('Ask anything')
    await user.type(textarea, 'Question')
    await user.upload(screen.getByLabelText('Upload files'), [
      new File(['notes'], 'first.txt', { type: 'text/plain' }),
      new File(['notes'], 'second.txt', { type: 'text/plain' }),
      new File(['notes'], 'third.txt', { type: 'text/plain' }),
    ])
    fireEvent.submit(getComposerForm(textarea))
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    await waitFor(() => expect(textarea).toBeEnabled())
    expect(textarea).toHaveValue('Question')
    expect(screen.getByText('third.txt')).toBeInTheDocument()

    if (change === 'changed text') {
      await user.clear(textarea)
      await user.type(textarea, 'Edited question')
    } else {
      await user.click(
        screen.getAllByRole('button', { name: 'Remove attachment' })[2]
      )
      expect(screen.queryByText('third.txt')).not.toBeInTheDocument()
      if (change === 'replaced attachment') {
        await user.upload(
          screen.getByLabelText('Upload files'),
          new File(['replacement'], 'replacement.txt', { type: 'text/plain' })
        )
      }
    }
    fireEvent.submit(getComposerForm(textarea))
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
    expect(post.mock.calls[1][0]).toBe('/pg/chat/completions')
    const resent = post.mock.calls[1][1] as ChatCompletionRequest
    const files = [
      {
        type: 'file',
        file: {
          filename: 'first.txt',
          file_data: 'data:text/plain;base64,bm90ZXM=',
        },
      },
      {
        type: 'file',
        file: {
          filename: 'second.txt',
          file_data: 'data:text/plain;base64,bm90ZXM=',
        },
      },
    ]
    if (change === 'changed text') {
      files.push({
        type: 'file',
        file: {
          filename: 'third.txt',
          file_data: 'data:text/plain;base64,bm90ZXM=',
        },
      })
    }
    if (change === 'replaced attachment') {
      files.push({
        type: 'file',
        file: {
          filename: 'replacement.txt',
          file_data: 'data:text/plain;base64,cmVwbGFjZW1lbnQ=',
        },
      })
    }
    expect(resent.messages).toEqual([
      {
        role: 'user',
        content: [
          {
            type: 'text',
            text: change === 'changed text' ? 'Edited question' : 'Question',
          },
          ...files,
        ],
      },
    ])
    await waitFor(() => expect(textarea).toHaveValue(''))
    expect(screen.queryByText('first.txt')).not.toBeInTheDocument()
  }
)

test('a successful repeated composer message preserves its previous user and assistant pair', async () => {
  const user = userEvent.setup()
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      id: 'reply',
      object: 'chat.completion',
      created: 1,
      model: 'model',
      choices: [
        {
          index: 0,
          message: { role: 'assistant', content: 'answer' },
          finish_reason: 'stop',
        },
      ],
    },
  })
  render(<ConversationComposer />)
  const textarea = screen.getByPlaceholderText('Ask anything')
  await user.type(textarea, 'Question')
  fireEvent.submit(getComposerForm(textarea))
  await waitFor(() => expect(textarea).toHaveValue(''))
  await user.type(textarea, 'Question')
  fireEvent.submit(getComposerForm(textarea))
  await waitFor(() => expect(post).toHaveBeenCalledTimes(2))
  expect((post.mock.calls[1][1] as ChatCompletionRequest).messages).toEqual([
    { role: 'user', content: 'Question' },
    { role: 'assistant', content: 'answer' },
    { role: 'user', content: 'Question' },
  ])
})

test('successful history still blocks a composer send above the full attachment limit before conversion', async () => {
  const user = userEvent.setup()
  const errorToast = vi.spyOn(toast, 'error')
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      id: 'reply',
      object: 'chat.completion',
      created: 1,
      model: 'model',
      choices: [
        {
          index: 0,
          message: { role: 'assistant', content: 'answer' },
          finish_reason: 'stop',
        },
      ],
    },
  })
  render(<ConversationComposer />)
  const textarea = screen.getByPlaceholderText('Ask anything')
  await user.type(textarea, 'Question')
  await user.upload(screen.getByLabelText('Upload files'), [
    new File(['notes'], 'first.txt', { type: 'text/plain' }),
    new File(['notes'], 'second.txt', { type: 'text/plain' }),
    new File(['notes'], 'third.txt', { type: 'text/plain' }),
  ])
  fireEvent.submit(getComposerForm(textarea))
  await waitFor(() => expect(textarea).toHaveValue(''))
  await user.type(textarea, 'Question')
  await user.upload(screen.getByLabelText('Upload files'), [
    new File(['notes'], 'fourth.txt', { type: 'text/plain' }),
    new File(['notes'], 'fifth.txt', { type: 'text/plain' }),
  ])
  const conversion = vi.spyOn(FileReader.prototype, 'readAsDataURL')
  fireEvent.submit(getComposerForm(textarea))
  expect(errorToast).toHaveBeenCalledWith(ATTACHMENT_LIMIT_ERROR)
  expect(conversion).not.toHaveBeenCalled()
  expect(post).toHaveBeenCalledTimes(1)
  expect(textarea).toHaveValue('Question')
  expect(screen.getByText('fifth.txt')).toBeInTheDocument()
})

test.each(['conversation switch', 'history edit', 'assistant edit'] as const)(
  '%s invalidates a rejected pair even when its message keys remain at the end',
  async (change) => {
    const initial: Message[] = [
      {
        key: 'earlier-user',
        from: 'user',
        versions: [{ id: 'earlier-user', content: 'Earlier' }],
      },
      {
        key: 'earlier-assistant',
        from: 'assistant',
        versions: [{ id: 'earlier-assistant', content: 'Earlier answer' }],
        status: 'complete',
      },
    ]
    const sendChat = vi
      .fn()
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(true)
    const { result, rerender } = renderHook(
      ({ conversationId }) => {
        const [messages, updateMessages] = useState(initial)
        return {
          ...usePlaygroundConversation({
            messages,
            updateMessages,
            sendChat,
            conversationId,
          }),
          messages,
          updateMessages,
        }
      },
      { initialProps: { conversationId: 'chat' } }
    )
    await act(async () => {
      expect(await result.current.handleSendMessage('Question')).toBe(false)
    })
    if (change === 'conversation switch') {
      rerender({ conversationId: 'other-chat' })
      rerender({ conversationId: 'chat' })
    } else if (change === 'history edit') {
      act(() =>
        result.current.updateMessages((previous) =>
          previous.map((message, index) =>
            index === 0
              ? {
                  ...message,
                  versions: [
                    { ...message.versions[0], content: 'Saved history edit' },
                  ],
                }
              : message
          )
        )
      )
    } else {
      act(() => result.current.handleEditMessage(result.current.messages[3]))
      act(() => result.current.applyEdit('Saved history edit', false))
    }
    const history = result.current.messages
    await act(async () => {
      expect(await result.current.handleSendMessage('Edited question')).toBe(
        true
      )
    })
    const resent = sendChat.mock.calls[1][0] as Message[]
    expect(resent).toHaveLength(6)
    expect(resent.slice(0, 4)).toEqual(history)
    expect(resent[4].versions[0].content).toBe('Edited question')
  }
)

test('rapid additions keep the first preview and reject the entire batch above the count limit', () => {
  const onError = vi.fn()
  render(
    <Composer
      accept={ATTACHMENT_ACCEPT}
      multiple
      maxFiles={1}
      onSubmit={() => false}
      onError={onError}
    />
  )
  const input = screen.getByLabelText('Upload files')
  act(() => {
    fireEvent.change(input, { target: { files: [imageFile('first.png')] } })
    fireEvent.change(input, { target: { files: [imageFile('second.png')] } })
  })
  expect(screen.getByAltText('first.png')).toBeInTheDocument()
  expect(screen.queryByAltText('second.png')).not.toBeInTheDocument()
  expect(onError).toHaveBeenCalledWith(
    expect.objectContaining({ code: 'max_files' })
  )
  expect(revoke).not.toHaveBeenCalled()
})

function ReservedComposer(props: Omit<PromptInputProps, 'children'>) {
  const onFilesChange = useAttachmentDraft()
  return (
    <Composer
      {...props}
      validateFiles={validateDraftCapacity}
      onFilesChange={onFilesChange}
    />
  )
}

test('the tab budget includes simultaneous drafts and history and releases a removed draft reservation', () => {
  const bytes = 'x'.repeat(2 * 1024 * 1024)
  const historyFile: FileUIPart = {
    type: 'file',
    filename: 'history.txt',
    mediaType: 'text/plain',
    url: `data:text/plain;base64,${btoa(bytes)}`,
  }
  for (const batch of [1, 2, 3]) {
    retainAttachments([historyFile, historyFile], `history-${batch}`)
  }
  const onError = vi.fn()
  render(
    <>
      {[1, 2, 3].map((id) => (
        <ReservedComposer
          key={id}
          accept={ATTACHMENT_ACCEPT}
          onSubmit={() => false}
          onError={onError}
        />
      ))}
    </>
  )
  const inputs = screen.getAllByLabelText('Upload files')
  for (const index of [0, 1, 2]) {
    fireEvent.change(inputs[index], {
      target: {
        files: [
          new File([bytes], `draft-${index}.txt`, { type: 'text/plain' }),
        ],
      },
    })
  }
  expect(screen.getByText('draft-0.txt')).toBeInTheDocument()
  expect(screen.getByText('draft-1.txt')).toBeInTheDocument()
  expect(screen.queryByText('draft-2.txt')).not.toBeInTheDocument()
  expect(onError).toHaveBeenLastCalledWith(
    expect.objectContaining({ message: ATTACHMENT_MEMORY_ERROR })
  )
  fireEvent.click(
    screen.getAllByRole('button', { name: 'Remove attachment' })[0]
  )
  fireEvent.change(inputs[2], {
    target: {
      files: [new File([bytes], 'draft-2.txt', { type: 'text/plain' })],
    },
  })
  expect(screen.getByText('draft-2.txt')).toBeInTheDocument()
})

test('Web Search cannot be turned off during attachment conversion and stays enabled in the request', async () => {
  const user = userEvent.setup()
  const config = {
    ...DEFAULT_CONFIG,
    model: 'model',
    stream: false,
    web_search: true,
  }
  const onConfigChange: PlaygroundInputProps['onConfigChange'] = vi.fn()
  let finishPost:
    | ((response: Awaited<ReturnType<typeof api.post>>) => void)
    | undefined
  const response = {
    data: {
      id: 'reply',
      object: 'chat.completion',
      created: 1,
      model: 'model',
      choices: [
        {
          index: 0,
          message: { role: 'assistant', content: 'answer' },
          finish_reason: 'stop',
        },
      ],
    },
  } as Awaited<ReturnType<typeof api.post>>
  const post = vi.spyOn(api, 'post').mockImplementation(
    () =>
      new Promise<Awaited<ReturnType<typeof api.post>>>((resolve) => {
        finishPost = resolve
      })
  )
  let reader: FileReader | undefined
  vi.spyOn(FileReader.prototype, 'readAsDataURL').mockImplementation(function (
    this: FileReader
  ) {
    // The FileReader callback is the only place the instance is reachable.
    // oxlint-disable-next-line typescript/no-this-alias -- the mock needs the reader instance.
    reader = this
  })

  render(
    <ConversationComposer config={config} onConfigChange={onConfigChange} />
  )
  const textarea = screen.getByPlaceholderText('Ask anything')
  await user.type(textarea, 'Question')
  await user.upload(screen.getByLabelText('Upload files'), imageFile())
  // The composer submit is the toolbar Send button, not PromptInputSubmit.
  await user.click(
    within(getComposerForm(textarea)).getAllByRole('button', {
      name: 'SendSend',
    })[0]
  )

  await waitFor(() => expect(reader).toBeDefined())
  const turnOffSearch = screen.getByRole('button', {
    name: 'Turn off Web Search',
  })
  const searchToggle = screen.getByRole('button', { name: 'Search' })
  expect(turnOffSearch).toBeDisabled()
  expect(searchToggle).toBeDisabled()
  await user.click(turnOffSearch)
  expect(onConfigChange).not.toHaveBeenCalled()
  expect(post).not.toHaveBeenCalled()

  await act(async () => {
    if (!reader) throw new Error('Attachment conversion did not start')
    Object.defineProperty(reader, 'result', {
      configurable: true,
      value: 'data:image/png;base64,aW1hZ2U=',
    })
    reader.dispatchEvent(new ProgressEvent('load'))
  })
  await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
  expect(post).toHaveBeenCalledWith(
    '/pg/chat/completions',
    expect.objectContaining({
      web_search_options: { search_context_size: 'medium' },
    }),
    expect.any(Object)
  )
  expect(turnOffSearch).toBeDisabled()
  await user.click(turnOffSearch)
  expect(onConfigChange).not.toHaveBeenCalled()
  await act(async () => {
    if (!finishPost) throw new Error('Chat request did not start')
    finishPost(response)
  })
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Turn off Web Search' })
    ).toBeEnabled()
  )
  await user.click(screen.getByRole('button', { name: 'Turn off Web Search' }))
  expect(onConfigChange).toHaveBeenLastCalledWith('web_search', false)
  expect(post).toHaveBeenCalledTimes(1)
})

test('a pending send disables draft mutation and a rejected replacement preserves its picker draft', async () => {
  const user = userEvent.setup()
  let finish: (accepted: boolean) => void = () => {}
  const onSubmit = vi.fn(
    () =>
      new Promise<boolean>((resolve) => {
        finish = resolve
      })
  )
  const { unmount } = render(
    <Composer accept={ATTACHMENT_ACCEPT} onSubmit={onSubmit} />
  )
  await user.upload(screen.getByLabelText('Upload files'), imageFile())
  await user.click(screen.getByRole('button', { name: 'Submit' }))
  await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
  expect(screen.getByLabelText('Upload files')).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Remove attachment' })
  ).toBeDisabled()
  expect(screen.getByRole('textbox', { name: 'Message' })).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Submit' })).toBeDisabled()
  await act(async () => finish(false))
  expect(screen.getByAltText('image.png')).toBeInTheDocument()
  unmount()

  const message: Message = {
    key: 'missing',
    from: 'user',
    versions: [
      {
        id: 'missing',
        content: 'Question',
        attachments: [
          {
            id: 'lost',
            filename: 'lost.txt',
            mediaType: 'text/plain',
            size: 4,
          },
        ],
      },
    ],
  }
  const replace = vi.fn(() => false)
  render(
    <AttachmentActionsContext.Provider value={{ replace, remove: vi.fn() }}>
      <PlaygroundMessageContent
        message={message}
        versionContent='Question'
        alignment='right'
        actions={null}
      />
    </AttachmentActionsContext.Provider>
  )
  await user.upload(
    screen.getByLabelText('Upload files'),
    imageFile('replacement.png')
  )
  await user.click(screen.getByRole('button', { name: 'Replace attachments' }))
  await waitFor(() => expect(replace).toHaveBeenCalledTimes(1))
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Replace attachments' })
    ).toBeEnabled()
  )
  expect(screen.getByAltText('replacement.png')).toBeInTheDocument()
})

test('missing media blocks edit-and-send and explicit recovery preserves other versions and shared media', () => {
  const [descriptor] = retainAttachments([
    {
      type: 'file',
      filename: 'live.txt',
      mediaType: 'text/plain',
      url: 'data:text/plain;base64,bGl2ZQ==',
    },
  ])
  const missing: Message = {
    key: 'missing',
    from: 'user',
    versions: [
      {
        id: 'missing',
        content: 'Question',
        attachments: [
          {
            id: 'lost',
            filename: 'lost.txt',
            mediaType: 'text/plain',
            size: 4,
          },
        ],
      },
      { id: 'older', content: 'Older text', attachments: [descriptor] },
    ],
  }
  const other: Message = {
    key: 'other',
    from: 'user',
    versions: [{ id: 'other', content: 'Other', attachments: [descriptor] }],
  }
  const sendChat = vi.fn().mockResolvedValue(true)
  const { result } = renderHook(() => {
    const [messages, updateMessages] = useState([missing, other])
    return {
      ...usePlaygroundConversation({ messages, updateMessages, sendChat }),
      messages,
    }
  })
  act(() => result.current.handleEditMessage(missing))
  act(() => result.current.applyEdit('Edited text', true))
  expect(sendChat).not.toHaveBeenCalled()
  expect(result.current.editingMessageKey).toBe('missing')
  expect(result.current.messages[0].versions[0].content).toBe('Question')
  act(() => {
    expect(
      result.current.attachmentActions.replace('missing', [
        {
          type: 'file',
          filename: 'new.txt',
          mediaType: 'text/plain',
          url: 'data:text/plain;base64,bmV3',
        },
      ])
    ).toBe(true)
  })
  expect(result.current.messages[0].versions[1]).toEqual(missing.versions[1])
  act(() => result.current.handleDeleteMessage(other))
  expect(resolveAttachment(descriptor)).toBeDefined()
  act(() => result.current.applyEdit('Edited text', true))
  expect(sendChat).toHaveBeenCalledTimes(1)
})

test('a nonstream transport rejection returns false and an explicit retry uses the same inline payload once', async () => {
  const post = vi
    .spyOn(api, 'post')
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce({
      data: {
        id: 'reply',
        object: 'chat.completion',
        created: 1,
        model: 'model',
        choices: [
          {
            index: 0,
            message: { role: 'assistant', content: 'answer' },
            finish_reason: 'stop',
          },
        ],
      },
    })
  const attachments = retainAttachments([
    {
      type: 'file',
      filename: 'notes.txt',
      mediaType: 'text/plain',
      url: 'data:text/plain;base64,bm90ZXM=',
    },
  ])
  const history: Message[] = [
    {
      key: 'user',
      from: 'user',
      versions: [{ id: 'user', content: 'Read', attachments }],
    },
    {
      key: 'assistant',
      from: 'assistant',
      versions: [{ id: 'assistant', content: '' }],
      status: 'loading',
    },
  ]
  const { result } = renderHook(() =>
    useChatHandler({
      config: { ...DEFAULT_CONFIG, stream: false },
      parameterEnabled: DEFAULT_PARAMETER_ENABLED,
      onMessageUpdate: vi.fn(),
    })
  )
  await act(async () => {
    expect(await result.current.sendChat(history)).toBe(false)
  })
  expect(post).toHaveBeenCalledTimes(1)
  await act(async () => {
    expect(await result.current.sendChat(history)).toBe(true)
  })
  expect(post).toHaveBeenCalledTimes(2)
  expect(post.mock.calls[0][0]).toBe('/pg/chat/completions')
  expect(post.mock.calls[0][1]).toEqual(post.mock.calls[1][1])
})

test('unavailable channels disable uploads while keeping the current draft and channel selection available', () => {
  const onSubmit = vi.fn().mockResolvedValue(true)
  render(
    <PlaygroundInput
      config={DEFAULT_CONFIG}
      onSubmit={onSubmit}
      canSend={false}
      channelUnavailable
      models={[{ label: 'model', value: 'model' }]}
      modelValue='model'
      onModelChange={vi.fn()}
      groups={[{ label: 'default', value: 'default', ratio: 1 }]}
      groupValue='default'
      onGroupChange={vi.fn()}
      onConfigChange={vi.fn()}
      onParameterEnabledChange={vi.fn()}
      parameterEnabled={DEFAULT_PARAMETER_ENABLED}
    />
  )
  expect(screen.getByLabelText('Upload files')).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Attach' })).toBeDisabled()
  for (const selector of screen.getAllByRole('combobox')) {
    expect(selector).toBeEnabled()
  }
  const textarea = screen.getByPlaceholderText('Ask anything')
  fireEvent.change(textarea, { target: { value: 'Keep draft' } })
  fireEvent.drop(getComposerForm(textarea), {
    dataTransfer: { types: ['Files'], files: [imageFile('disabled.png')] },
  })
  expect(screen.queryByAltText('disabled.png')).not.toBeInTheDocument()
  expect(textarea).toHaveValue('Keep draft')
  const composer = getComposerForm(textarea)
  for (const send of within(composer).getAllByRole('button', {
    name: 'SendSend',
  })) {
    expect(send).toBeDisabled()
  }
  fireEvent.submit(composer)
  expect(onSubmit).not.toHaveBeenCalled()
})

test('unmounting during conversion cannot submit the previous account draft', async () => {
  let finish: (response: Response) => void = () => {}
  vi.mocked(fetch).mockImplementationOnce(
    () =>
      new Promise<Response>((resolve) => {
        finish = resolve
      })
  )
  const onSubmit = vi.fn()
  const { unmount } = render(<Composer onSubmit={onSubmit} />)
  const user = userEvent.setup()
  await user.upload(screen.getByLabelText('Upload files'), imageFile())
  await user.click(screen.getByRole('button', { name: 'Submit' }))
  unmount()
  act(() =>
    useAuthStore
      .getState()
      .auth.setUser({ id: 102, username: 'other', role: 1 })
  )
  const converted = vi
    .spyOn(FileReader.prototype, 'readAsDataURL')
    .mockImplementation(function (this: FileReader) {
      Object.defineProperty(this, 'result', {
        configurable: true,
        value: 'data:image/png;base64,aW1hZ2U=',
      })
      this.dispatchEvent(new ProgressEvent('load'))
    })
  await act(async () =>
    finish({
      ok: true,
      blob: async () => new Blob(['image'], { type: 'image/png' }),
    } as Response)
  )
  expect(converted).toHaveBeenCalledTimes(1)
  expect(onSubmit).not.toHaveBeenCalled()
})
