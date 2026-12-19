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
/* eslint-disable react-refresh/only-export-components */
'use client'

import type { ChatStatus, FileUIPart } from 'ai'
import {
  ImageIcon,
  Loader2Icon,
  MicIcon,
  PaperclipIcon,
  PlusIcon,
  SendIcon,
  SquareIcon,
  XIcon,
} from 'lucide-react'
import { nanoid } from 'nanoid'
import {
  type ChangeEvent,
  type ChangeEventHandler,
  Children,
  type ClipboardEventHandler,
  type ComponentProps,
  createContext,
  type FormEvent,
  type FormEventHandler,
  Fragment,
  type HTMLAttributes,
  type KeyboardEventHandler,
  type PropsWithChildren,
  type ReactNode,
  type RefObject,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
} from '@/components/ui/command'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import {
  HoverCard,
  HoverCardContent,
  HoverCardTrigger,
} from '@/components/ui/hover-card'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupTextarea,
} from '@/components/ui/input-group'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { cn } from '@/lib/utils'

// ============================================================================
// Provider Context & Types
// ============================================================================

export type AttachmentsContext = {
  files: PromptInputFile[]
  add: (files: File[] | FileList) => void
  remove: (id: string) => void
  clear: () => void
  openFileDialog: () => void
  fileInputRef: RefObject<HTMLInputElement | null>
  disabled?: boolean
}

export type TextInputContext = {
  value: string
  setInput: (v: string) => void
  clear: () => void
}

export type PromptInputControllerProps = {
  textInput: TextInputContext
  attachments: AttachmentsContext
  /** INTERNAL: Allows PromptInput to register its file textInput + "open" callback */
  __registerFileInput: (
    ref: RefObject<HTMLInputElement | null>,
    open: () => void
  ) => void
}

const PromptInputController = createContext<PromptInputControllerProps | null>(
  null
)
const ProviderAttachmentsContext = createContext<AttachmentsContext | null>(
  null
)

export const usePromptInputController = () => {
  const ctx = useContext(PromptInputController)
  if (!ctx) {
    throw new Error(
      'Wrap your component inside <PromptInputProvider> to use usePromptInputController().'
    )
  }
  return ctx
}

// Optional variants (do NOT throw). Useful for dual-mode components.
const useOptionalPromptInputController = () => useContext(PromptInputController)

export const useProviderAttachments = () => {
  const ctx = useContext(ProviderAttachmentsContext)
  if (!ctx) {
    throw new Error(
      'Wrap your component inside <PromptInputProvider> to use useProviderAttachments().'
    )
  }
  return ctx
}

const useOptionalProviderAttachments = () =>
  useContext(ProviderAttachmentsContext)

export type PromptInputProviderProps = PropsWithChildren<{
  initialInput?: string
}>

/**
 * Optional global provider that lifts PromptInput state outside of PromptInput.
 * If you don't use it, PromptInput stays fully self-managed.
 */
export function PromptInputProvider({
  initialInput: initialTextInput = '',
  children,
}: PromptInputProviderProps) {
  // ----- textInput state
  const [textInput, setTextInput] = useState(initialTextInput)
  const clearInput = useCallback(() => setTextInput(''), [])

  // ----- attachments state (global when wrapped)
  const [, setAttachements] = useState<PromptInputFile[]>([])
  const attachmentsRef = useRef<PromptInputFile[]>([])
  useEffect(
    () => () => {
      for (const file of attachmentsRef.current) URL.revokeObjectURL(file.url)
    },
    []
  )
  const fileInputRef = useRef<HTMLInputElement | null>(null)
  const openRef = useRef<() => void>(() => {})

  const add = useCallback((files: File[] | FileList) => {
    const incoming = [...files]
    if (incoming.length === 0) return

    const next = [
      ...attachmentsRef.current,
      ...incoming.map((file) => ({
        id: nanoid(),
        type: 'file' as const,
        url: URL.createObjectURL(file),
        mediaType: file.type,
        filename: file.name,
        size: file.size,
      })),
    ]
    attachmentsRef.current = next
    setAttachements(next)
  }, [])

  const remove = useCallback((id: string) => {
    const found = attachmentsRef.current.find((file) => file.id === id)
    if (found) URL.revokeObjectURL(found.url)
    const next = attachmentsRef.current.filter((file) => file.id !== id)
    attachmentsRef.current = next
    setAttachements(next)
  }, [])

  const clear = useCallback(() => {
    for (const file of attachmentsRef.current) URL.revokeObjectURL(file.url)
    attachmentsRef.current = []
    setAttachements([])
  }, [])

  const openFileDialog = useCallback(() => {
    openRef.current?.()
  }, [])

  // Publish state updates to consumers while keeping reads synchronous.
  const attachments: AttachmentsContext = {
    get files() {
      return attachmentsRef.current
    },
    add,
    remove,
    clear,
    openFileDialog,
    fileInputRef,
  }

  const __registerFileInput = useCallback(
    (ref: RefObject<HTMLInputElement | null>, open: () => void) => {
      fileInputRef.current = ref.current
      openRef.current = open
    },
    []
  )

  const controller: PromptInputControllerProps = {
    textInput: {
      value: textInput,
      setInput: setTextInput,
      clear: clearInput,
    },
    attachments,
    __registerFileInput,
  }

  return (
    <PromptInputController.Provider value={controller}>
      <ProviderAttachmentsContext.Provider value={attachments}>
        {children}
      </ProviderAttachmentsContext.Provider>
    </PromptInputController.Provider>
  )
}

// ============================================================================
// Component Context & Hooks
// ============================================================================

const LocalAttachmentsContext = createContext<AttachmentsContext | null>(null)

export const usePromptInputAttachments = () => {
  // Dual-mode: prefer provider if present, otherwise use local
  const provider = useOptionalProviderAttachments()
  const local = useContext(LocalAttachmentsContext)
  const context = local ?? provider
  if (!context) {
    throw new Error(
      'usePromptInputAttachments must be used within a PromptInput or PromptInputProvider'
    )
  }
  return context
}

export type PromptInputAttachmentProps = HTMLAttributes<HTMLDivElement> & {
  data: FileUIPart & { id: string }
  onRemove?: () => void
  disabled?: boolean
  className?: string
}

export function PromptInputAttachment({
  data,
  onRemove,
  disabled,
  className,
  ...props
}: PromptInputAttachmentProps) {
  const { t } = useTranslation()
  const local = useContext(LocalAttachmentsContext)
  const provider = useOptionalProviderAttachments()
  const attachments = local ?? provider
  const remove =
    onRemove ?? (attachments ? () => attachments.remove(data.id) : undefined)

  const filename = data.filename || ''

  const mediaType =
    data.mediaType?.startsWith('image/') && data.url ? 'image' : 'file'
  const isImage = mediaType === 'image'

  const attachmentLabel = filename || (isImage ? 'Image' : 'Attachment')

  return (
    <PromptInputHoverCard>
      <PromptInputHoverCardTrigger
        render={
          <div
            className={cn(
              'group border-border hover:bg-accent hover:text-accent-foreground dark:hover:bg-accent/50 relative flex h-8 cursor-default items-center gap-1.5 rounded-md border px-1.5 text-sm font-medium transition-all select-none',
              className
            )}
            key={data.id}
            {...props}
          />
        }
      >
        <div className='relative size-5 shrink-0'>
          <div className='bg-background absolute inset-0 flex size-5 items-center justify-center overflow-hidden rounded transition-opacity group-hover:opacity-0'>
            {isImage ? (
              <img
                alt={filename || 'attachment'}
                className='size-5 object-cover'
                height={20}
                src={data.url}
                width={20}
              />
            ) : (
              <div className='text-muted-foreground flex size-5 items-center justify-center'>
                <PaperclipIcon className='size-3' />
              </div>
            )}
          </div>
          {remove && (
            <Button
              aria-label={t('Remove attachment')}
              className='absolute inset-0 size-5 cursor-pointer rounded p-0 opacity-0 transition-opacity group-hover:pointer-events-auto group-hover:opacity-100 focus-visible:opacity-100 [&>svg]:size-2.5'
              disabled={disabled || attachments?.disabled}
              onClick={(e) => {
                e.stopPropagation()
                remove()
              }}
              type='button'
              variant='ghost'
            >
              <XIcon />
              <span className='sr-only'>{t('Remove')}</span>
            </Button>
          )}
        </div>

        <span className='flex-1 truncate'>{attachmentLabel}</span>
      </PromptInputHoverCardTrigger>
      <PromptInputHoverCardContent className='w-auto p-2'>
        <div className='w-auto space-y-3'>
          {isImage && (
            <div className='flex max-h-96 w-96 items-center justify-center overflow-hidden rounded-md border'>
              <img
                alt={filename || 'attachment preview'}
                className='max-h-full max-w-full object-contain'
                height={384}
                src={data.url}
                width={448}
              />
            </div>
          )}
          <div className='flex items-center gap-2.5'>
            <div className='min-w-0 flex-1 space-y-1 px-0.5'>
              <h4 className='truncate text-sm leading-none font-semibold'>
                {filename || (isImage ? 'Image' : 'Attachment')}
              </h4>
              {data.mediaType && (
                <p className='text-muted-foreground truncate font-mono text-xs'>
                  {data.mediaType}
                </p>
              )}
            </div>
          </div>
        </div>
      </PromptInputHoverCardContent>
    </PromptInputHoverCard>
  )
}

export type PromptInputAttachmentsProps = Omit<
  HTMLAttributes<HTMLDivElement>,
  'children'
> & {
  children: (attachment: FileUIPart & { id: string }) => ReactNode
}

export function PromptInputAttachments({
  children,
}: PromptInputAttachmentsProps) {
  const attachments = usePromptInputAttachments()

  if (!attachments.files.length) {
    return null
  }

  return attachments.files.map((file) => (
    <Fragment key={file.id}>{children(file)}</Fragment>
  ))
}

export type PromptInputActionAddAttachmentsProps = ComponentProps<
  typeof DropdownMenuItem
> & {
  label?: string
}

export const PromptInputActionAddAttachments = ({
  label,
  ...props
}: PromptInputActionAddAttachmentsProps) => {
  const { t } = useTranslation()
  const resolvedLabel = label ?? t('Add photos or files')
  const attachments = usePromptInputAttachments()

  return (
    <DropdownMenuItem
      {...props}
      disabled={props.disabled || attachments.disabled}
      onClick={(event) => {
        props.onClick?.(event)
        if (!event.defaultPrevented && !attachments.disabled) {
          attachments.openFileDialog()
        }
      }}
    >
      <ImageIcon className='mr-2 size-4' /> {resolvedLabel}
    </DropdownMenuItem>
  )
}

export type PromptInputFile = FileUIPart & { id: string; size?: number }

export type PromptInputMessage = {
  text?: string
  files?: PromptInputFile[]
}

export type PromptInputProps = Omit<
  HTMLAttributes<HTMLFormElement>,
  'onSubmit' | 'onError'
> & {
  accept?: string // e.g., "image/*" or leave undefined for any
  multiple?: boolean
  // When true, accepts drops anywhere on document. Default false (opt-in).
  globalDrop?: boolean
  // Render a hidden input with given name and keep it in sync for native form posts. Default false.
  syncHiddenInput?: boolean
  // Minimal constraints
  maxFiles?: number
  maxFileSize?: number // bytes
  maxTotalFileSize?: number
  attachmentIdleMs?: number
  disabled?: boolean
  attachmentsDisabled?: boolean
  validateFiles?: (incoming: File[], currentBytes: number) => string | undefined
  onFilesChange?: (files: PromptInputFile[]) => void
  onSubmittingChange?: (submitting: boolean) => void
  beforeSubmit?: (files: PromptInputFile[]) => boolean
  onError?: (err: {
    code: 'max_files' | 'max_file_size' | 'accept' | 'conversion' | 'expired'
    message: string
  }) => void
  onSubmit: (
    message: PromptInputMessage,
    event: FormEvent<HTMLFormElement>
  ) => void | boolean | Promise<void | boolean>
  /**
   * Optional className applied to the inner InputGroup wrapper
   * (useful for layout or semantic radius utilities such as rounded-xl).
   */
  groupClassName?: string
}

export const PromptInput = ({
  className,
  groupClassName,
  accept,
  multiple,
  globalDrop,
  syncHiddenInput,
  maxFiles,
  maxFileSize,
  maxTotalFileSize,
  attachmentIdleMs,
  disabled = false,
  attachmentsDisabled = false,
  validateFiles,
  onFilesChange,
  onSubmittingChange,
  beforeSubmit,
  onError,
  onSubmit,
  children,
  ...props
}: PromptInputProps) => {
  const { t } = useTranslation()
  // Try to use a provider controller if present
  const controller = useOptionalPromptInputController()
  const usingProvider = !!controller

  // Refs
  const inputRef = useRef<HTMLInputElement | null>(null)
  const formRef = useRef<HTMLFormElement | null>(null)
  const fileSizes = useRef(new Map<string, number>())
  const localFilesRef = useRef<PromptInputFile[]>([])
  const submitting = useRef(false)
  const [isSubmitting, setIsSubmitting] = useState(false)
  const mounted = useRef(true)
  const latest = useRef({
    disabled,
    attachmentsDisabled,
    onSubmit,
    onFilesChange,
    onSubmittingChange,
    beforeSubmit,
  })
  latest.current = {
    disabled,
    attachmentsDisabled,
    onSubmit,
    onFilesChange,
    onSubmittingChange,
    beforeSubmit,
  }
  const idleTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)

  // ----- Local attachments (only used when no provider)
  const [items, setItems] = useState<PromptInputFile[]>([])
  const files = usingProvider ? controller.attachments.files : items

  const openFileDialogLocal = useCallback(() => {
    inputRef.current?.click()
  }, [])

  const matchesAccept = useCallback(
    (f: Pick<File, 'name' | 'type'>) => {
      if (!accept || accept.trim() === '') {
        return true
      }
      return accept.split(',').some((pattern) => {
        const token = pattern.trim().toLowerCase()
        if (token.startsWith('.')) return f.name.toLowerCase().endsWith(token)
        if (token.endsWith('/*')) return f.type.startsWith(token.slice(0, -1))
        return token === f.type.toLowerCase()
      })
    },
    [accept]
  )

  const add = useCallback(
    (fileList: File[] | FileList) => {
      if (
        latest.current.disabled ||
        latest.current.attachmentsDisabled ||
        submitting.current
      ) {
        return
      }
      const incoming = [...fileList]
      if (incoming.length === 0) return
      if (incoming.some((file) => !matchesAccept(file))) {
        onError?.({
          code: 'accept',
          message: t('No files match the accepted types.'),
        })
        return
      }
      const currentFiles =
        controller?.attachments.files ?? localFilesRef.current
      const currentBytes = currentFiles.reduce(
        (sum, file) =>
          sum + (file.size ?? fileSizes.current.get(file.url) ?? 0),
        0
      )
      const incomingBytes = incoming.reduce((sum, file) => sum + file.size, 0)
      if (
        incoming.some(
          (file) => maxFileSize !== undefined && file.size > maxFileSize
        ) ||
        (maxTotalFileSize !== undefined &&
          currentBytes + incomingBytes > maxTotalFileSize)
      ) {
        onError?.({
          code: 'max_file_size',
          message: t('All files exceed the maximum size.'),
        })
        return
      }
      if (
        maxFiles !== undefined &&
        currentFiles.length + incoming.length > maxFiles
      ) {
        onError?.({
          code: 'max_files',
          message: t('Too many files. Some were not added.'),
        })
        return
      }
      const validationError = validateFiles?.(incoming, currentBytes)
      if (validationError) {
        onError?.({ code: 'max_file_size', message: validationError })
        return
      }
      if (controller) {
        controller.attachments.add(incoming)
        latest.current.onFilesChange?.(controller.attachments.files)
        return
      }
      const next = incoming.map((file) => {
        const url = URL.createObjectURL(file)
        fileSizes.current.set(url, file.size)
        return {
          id: nanoid(),
          type: 'file' as const,
          url,
          mediaType: file.type,
          filename: file.name,
          size: file.size,
        }
      })
      const nextFiles = [...currentFiles, ...next]
      localFilesRef.current = nextFiles
      latest.current.onFilesChange?.(nextFiles)
      setItems(nextFiles)
    },
    [
      controller,
      matchesAccept,
      maxFiles,
      maxFileSize,
      maxTotalFileSize,
      onError,
      t,
      validateFiles,
    ]
  )

  const remove = useMemo(
    () =>
      controller
        ? (id: string) => {
            if (latest.current.disabled || submitting.current) return
            controller.attachments.remove(id)
            latest.current.onFilesChange?.(controller.attachments.files)
          }
        : (id: string) => {
            if (latest.current.disabled || submitting.current) return
            const found = localFilesRef.current.find((file) => file.id === id)
            if (found) {
              URL.revokeObjectURL(found.url)
              fileSizes.current.delete(found.url)
            }
            const next = localFilesRef.current.filter((file) => file.id !== id)
            localFilesRef.current = next
            latest.current.onFilesChange?.(next)
            setItems(next)
          },
    [controller]
  )

  const clear = useMemo(
    () =>
      controller
        ? () => {
            controller.attachments.clear()
            latest.current.onFilesChange?.([])
          }
        : () => {
            for (const file of localFilesRef.current) {
              URL.revokeObjectURL(file.url)
            }
            fileSizes.current.clear()
            localFilesRef.current = []
            latest.current.onFilesChange?.([])
            setItems([])
          },
    [controller]
  )

  const openFileDialog = useMemo(
    () => () => {
      if (
        !latest.current.disabled &&
        !latest.current.attachmentsDisabled &&
        !submitting.current
      ) {
        openFileDialogLocal()
      }
    },
    [openFileDialogLocal]
  )

  // Let provider know about our hidden file input so external menus can call openFileDialog()
  useEffect(() => {
    if (!usingProvider) return
    controller.__registerFileInput(inputRef, openFileDialog)
  }, [usingProvider, controller, openFileDialog])

  // Note: File input cannot be programmatically set for security reasons
  // The syncHiddenInput prop is no longer functional
  useEffect(() => {
    if (syncHiddenInput && inputRef.current && files.length === 0) {
      inputRef.current.value = ''
    }
  }, [files, syncHiddenInput])

  // Attach drop handlers on nearest form and document (opt-in)
  useEffect(() => {
    const form = formRef.current
    if (!form) return

    const onDragOver = (e: DragEvent) => {
      if (e.dataTransfer?.types?.includes('Files')) {
        e.preventDefault()
      }
    }
    const onDrop = (e: DragEvent) => {
      if (e.dataTransfer?.types?.includes('Files')) {
        e.preventDefault()
      }
      if (e.dataTransfer?.files && e.dataTransfer.files.length > 0) {
        add(e.dataTransfer.files)
      }
    }
    form.addEventListener('dragover', onDragOver)
    form.addEventListener('drop', onDrop)
    return () => {
      form.removeEventListener('dragover', onDragOver)
      form.removeEventListener('drop', onDrop)
    }
  }, [add])

  useEffect(() => {
    if (!globalDrop) return

    const onDragOver = (e: DragEvent) => {
      if (e.dataTransfer?.types?.includes('Files')) {
        e.preventDefault()
      }
    }
    const onDrop = (e: DragEvent) => {
      if (e.dataTransfer?.types?.includes('Files')) {
        e.preventDefault()
      }
      if (e.target instanceof Node && formRef.current?.contains(e.target)) {
        return
      }
      if (e.dataTransfer?.files && e.dataTransfer.files.length > 0) {
        add(e.dataTransfer.files)
      }
    }
    document.addEventListener('dragover', onDragOver)
    document.addEventListener('drop', onDrop)
    return () => {
      document.removeEventListener('dragover', onDragOver)
      document.removeEventListener('drop', onDrop)
    }
  }, [add, globalDrop])

  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
      if (idleTimer.current !== undefined) clearTimeout(idleTimer.current)
      for (const file of localFilesRef.current) URL.revokeObjectURL(file.url)
      latest.current.onFilesChange?.([])
    }
  }, [])

  useEffect(() => {
    if (!attachmentIdleMs || files.length === 0 || isSubmitting) return
    const form = formRef.current
    const resetIdle = () => {
      if (idleTimer.current !== undefined) clearTimeout(idleTimer.current)
      idleTimer.current = setTimeout(() => {
        clear()
        onError?.({
          code: 'expired',
          message: t(
            'Draft attachments expired. Reselect them before sending.'
          ),
        })
      }, attachmentIdleMs)
    }
    resetIdle()
    form?.addEventListener('input', resetIdle)
    form?.addEventListener('pointerdown', resetIdle)
    return () => {
      if (idleTimer.current !== undefined) clearTimeout(idleTimer.current)
      form?.removeEventListener('input', resetIdle)
      form?.removeEventListener('pointerdown', resetIdle)
    }
  }, [attachmentIdleMs, clear, files, isSubmitting, onError, t])

  const handleChange: ChangeEventHandler<HTMLInputElement> = (event) => {
    if (event.currentTarget.files) {
      add(event.currentTarget.files)
      event.currentTarget.value = ''
    }
  }

  const convertBlobUrlToDataUrl = async (url: string): Promise<string> => {
    const response = await fetch(url)
    if (!response.ok) throw new Error('Attachment read failed')
    const blob = await response.blob()
    return new Promise((resolve, reject) => {
      const reader = new FileReader()
      reader.addEventListener(
        'load',
        () => {
          if (typeof reader.result === 'string') resolve(reader.result)
          else reject(new Error('Attachment read failed'))
        },
        { once: true }
      )
      reader.addEventListener('error', reject, { once: true })
      reader.readAsDataURL(blob)
    })
  }

  const ctx = useMemo<AttachmentsContext>(
    () => ({
      files,
      add,
      remove,
      clear,
      openFileDialog,
      fileInputRef: inputRef,
      disabled: disabled || isSubmitting,
    }),
    [files, add, remove, clear, openFileDialog, disabled, isSubmitting]
  )

  const handleSubmit: FormEventHandler<HTMLFormElement> = async (event) => {
    event.preventDefault()
    if (disabled || submitting.current) return
    const submittedFiles =
      controller?.attachments.files ?? localFilesRef.current
    if (
      submittedFiles.some(
        (file) =>
          !matchesAccept({ name: file.filename ?? '', type: file.mediaType })
      )
    ) {
      onError?.({
        code: 'accept',
        message: t('No files match the accepted types.'),
      })
      return
    }
    const bytes = submittedFiles.reduce(
      (sum, file) => sum + (file.size ?? 0),
      0
    )
    if (
      submittedFiles.some(
        (file) =>
          maxFileSize !== undefined &&
          (file.size === undefined || file.size > maxFileSize)
      ) ||
      (maxTotalFileSize !== undefined && bytes > maxTotalFileSize)
    ) {
      onError?.({
        code: 'max_file_size',
        message: t('All files exceed the maximum size.'),
      })
      return
    }
    if (maxFiles !== undefined && submittedFiles.length > maxFiles) {
      onError?.({
        code: 'max_files',
        message: t('Too many files. Some were not added.'),
      })
      return
    }
    if (latest.current.beforeSubmit?.(submittedFiles) === false) return
    const form = event.currentTarget
    const messageInput = form.elements.namedItem('message')
    const text = usingProvider
      ? controller.textInput.value
      : String(new FormData(form).get('message') ?? '')
    submitting.current = true
    setIsSubmitting(true)
    latest.current.onSubmittingChange?.(true)
    if (idleTimer.current !== undefined) clearTimeout(idleTimer.current)
    try {
      let convertedFiles: PromptInputFile[]
      try {
        convertedFiles = await Promise.all(
          submittedFiles.map(async (item) => ({
            ...item,
            url: item.url.startsWith('blob:')
              ? await convertBlobUrlToDataUrl(item.url)
              : item.url,
          }))
        )
      } catch {
        onError?.({
          code: 'conversion',
          message: t(
            'Could not read attachments. Reselect them and try again.'
          ),
        })
        return
      }
      if (!mounted.current || latest.current.disabled) return
      const result = await latest.current.onSubmit(
        { text, files: convertedFiles },
        event
      )
      if (result === false || !mounted.current) return
      clear()
      if (usingProvider) controller.textInput.clear()
      else if (
        (messageInput instanceof HTMLTextAreaElement ||
          messageInput instanceof HTMLInputElement) &&
        messageInput.value === text
      ) {
        form.reset()
      }
    } catch {
      // A rejected send retains the exact draft; never retry a paid request here.
    } finally {
      submitting.current = false
      if (mounted.current) {
        setIsSubmitting(false)
        latest.current.onSubmittingChange?.(false)
      }
    }
  }

  // Render with or without local provider
  const inner = (
    <>
      <input
        accept={accept}
        disabled={disabled || attachmentsDisabled || isSubmitting}
        aria-label={t('Upload files')}
        className='hidden'
        multiple={multiple}
        onChange={handleChange}
        ref={inputRef}
        title={t('Upload files')}
        type='file'
      />
      <form
        ref={formRef}
        className={cn('w-full', className)}
        onSubmit={handleSubmit}
        {...props}
      >
        <InputGroup className={groupClassName}>{children}</InputGroup>
      </form>
    </>
  )

  return (
    <LocalAttachmentsContext.Provider value={ctx}>
      {inner}
    </LocalAttachmentsContext.Provider>
  )
}

export type PromptInputBodyProps = HTMLAttributes<HTMLDivElement>

export const PromptInputBody = ({
  className,
  ...props
}: PromptInputBodyProps) => (
  <div className={cn('contents', className)} {...props} />
)

export type PromptInputTextareaProps = ComponentProps<typeof InputGroupTextarea>

export const PromptInputTextarea = ({
  onChange,
  className,
  placeholder,
  ...props
}: PromptInputTextareaProps) => {
  const { t } = useTranslation()
  const controller = useOptionalPromptInputController()
  const attachments = usePromptInputAttachments()
  const resolvedPlaceholder = placeholder ?? t('What would you like to know?')
  const [isComposing, setIsComposing] = useState(false)

  const handleKeyDown: KeyboardEventHandler<HTMLTextAreaElement> = (e) => {
    if (props.disabled || attachments.disabled) return
    if (e.key === 'Enter') {
      if (isComposing || e.nativeEvent.isComposing) {
        return
      }
      if (e.shiftKey) {
        return
      }
      e.preventDefault()
      e.currentTarget.form?.requestSubmit()
    }

    // Remove last attachment when Backspace is pressed and textarea is empty
    if (
      e.key === 'Backspace' &&
      e.currentTarget.value === '' &&
      attachments.files.length > 0
    ) {
      e.preventDefault()
      const lastAttachment = attachments.files.at(-1)
      if (lastAttachment) {
        attachments.remove(lastAttachment.id)
      }
    }
  }

  const handlePaste: ClipboardEventHandler<HTMLTextAreaElement> = (event) => {
    if (props.disabled || attachments.disabled) return
    const items = event.clipboardData?.items

    if (!items) {
      return
    }

    const files: File[] = []

    for (const item of items) {
      if (item.kind === 'file') {
        const file = item.getAsFile()
        if (file) {
          files.push(file)
        }
      }
    }

    if (files.length > 0) {
      event.preventDefault()
      attachments.add(files)
    }
  }

  const controlledProps = controller
    ? {
        value: controller.textInput.value,
        onChange: (e: ChangeEvent<HTMLTextAreaElement>) => {
          controller.textInput.setInput(e.currentTarget.value)
          onChange?.(e)
        },
      }
    : {
        onChange,
      }

  return (
    <InputGroupTextarea
      className={cn(
        'field-sizing-content max-h-48 min-h-16 break-all',
        className
      )}
      name='message'
      onCompositionEnd={() => setIsComposing(false)}
      onCompositionStart={() => setIsComposing(true)}
      onKeyDown={handleKeyDown}
      onPaste={handlePaste}
      placeholder={resolvedPlaceholder}
      {...props}
      {...controlledProps}
      disabled={props.disabled || attachments.disabled}
    />
  )
}

export type PromptInputHeaderProps = Omit<
  ComponentProps<typeof InputGroupAddon>,
  'align'
>

export const PromptInputHeader = ({
  className,
  ...props
}: PromptInputHeaderProps) => (
  <InputGroupAddon
    align='block-end'
    className={cn('order-first flex-wrap gap-1', className)}
    {...props}
  />
)

export type PromptInputFooterProps = Omit<
  ComponentProps<typeof InputGroupAddon>,
  'align'
>

export const PromptInputFooter = ({
  className,
  ...props
}: PromptInputFooterProps) => (
  <InputGroupAddon
    align='block-end'
    className={cn('justify-between gap-1', className)}
    {...props}
  />
)

export type PromptInputToolsProps = HTMLAttributes<HTMLDivElement>

export const PromptInputTools = ({
  className,
  ...props
}: PromptInputToolsProps) => (
  <div className={cn('flex items-center gap-1', className)} {...props} />
)

export type PromptInputButtonProps = ComponentProps<typeof InputGroupButton>

export const PromptInputButton = ({
  variant = 'ghost',
  className,
  size,
  ...props
}: PromptInputButtonProps) => {
  const newSize =
    size ?? (Children.count(props.children) > 1 ? 'sm' : 'icon-sm')

  return (
    <InputGroupButton
      className={cn(className)}
      size={newSize}
      type='button'
      variant={variant}
      {...props}
    />
  )
}

export type PromptInputActionMenuProps = ComponentProps<typeof DropdownMenu>
export const PromptInputActionMenu = (props: PromptInputActionMenuProps) => (
  <DropdownMenu {...props} />
)

export type PromptInputActionMenuTriggerProps = PromptInputButtonProps

export const PromptInputActionMenuTrigger = ({
  className,
  children,
  ...props
}: PromptInputActionMenuTriggerProps) => (
  <DropdownMenuTrigger
    render={<PromptInputButton className={className} {...props} />}
  >
    {children ?? <PlusIcon className='size-4' />}
  </DropdownMenuTrigger>
)

export type PromptInputActionMenuContentProps = ComponentProps<
  typeof DropdownMenuContent
>
export const PromptInputActionMenuContent = ({
  className,
  ...props
}: PromptInputActionMenuContentProps) => (
  <DropdownMenuContent align='start' className={cn(className)} {...props} />
)

export type PromptInputActionMenuItemProps = ComponentProps<
  typeof DropdownMenuItem
>
export const PromptInputActionMenuItem = ({
  className,
  ...props
}: PromptInputActionMenuItemProps) => (
  <DropdownMenuItem className={cn(className)} {...props} />
)

// Note: Actions that perform side-effects (like opening a file dialog)
// are provided in opt-in modules (e.g., prompt-input-attachments).

export type PromptInputSubmitProps = ComponentProps<typeof InputGroupButton> & {
  status?: ChatStatus
}

export const PromptInputSubmit = ({
  className,
  variant = 'default',
  size = 'icon-sm',
  status,
  children,
  ...props
}: PromptInputSubmitProps) => {
  const { t } = useTranslation()
  const local = useContext(LocalAttachmentsContext)
  const provider = useOptionalProviderAttachments()
  let Icon = <SendIcon className='size-4' />

  if (status === 'submitted') {
    Icon = <Loader2Icon className='size-4 animate-spin' />
  } else if (status === 'streaming') {
    Icon = <SquareIcon className='size-4' />
  } else if (status === 'error') {
    Icon = <XIcon className='size-4' />
  }

  return (
    <InputGroupButton
      aria-label={t('Submit')}
      className={cn(className)}
      size={size}
      type='submit'
      variant={variant}
      {...props}
      disabled={props.disabled || (local ?? provider)?.disabled}
    >
      {children ?? Icon}
    </InputGroupButton>
  )
}

interface SpeechRecognition extends EventTarget {
  continuous: boolean
  interimResults: boolean
  lang: string
  start(): void
  stop(): void
  onstart: ((this: SpeechRecognition, ev: Event) => void) | null
  onend: ((this: SpeechRecognition, ev: Event) => void) | null
  onresult:
    | ((this: SpeechRecognition, ev: SpeechRecognitionEvent) => void)
    | null
  onerror:
    | ((this: SpeechRecognition, ev: SpeechRecognitionErrorEvent) => void)
    | null
}

interface SpeechRecognitionEvent extends Event {
  results: SpeechRecognitionResultList
}

type SpeechRecognitionResultList = {
  readonly length: number
  item(index: number): SpeechRecognitionResult
  [index: number]: SpeechRecognitionResult
}

type SpeechRecognitionResult = {
  readonly length: number
  item(index: number): SpeechRecognitionAlternative
  [index: number]: SpeechRecognitionAlternative
  isFinal: boolean
}

type SpeechRecognitionAlternative = {
  transcript: string
  confidence: number
}

interface SpeechRecognitionErrorEvent extends Event {
  error: string
}

declare global {
  interface Window {
    SpeechRecognition: {
      new (): SpeechRecognition
    }
    webkitSpeechRecognition: {
      new (): SpeechRecognition
    }
  }
}

export type PromptInputSpeechButtonProps = ComponentProps<
  typeof PromptInputButton
> & {
  textareaRef?: RefObject<HTMLTextAreaElement | null>
  onTranscriptionChange?: (text: string) => void
}

export const PromptInputSpeechButton = ({
  className,
  textareaRef,
  onTranscriptionChange,
  ...props
}: PromptInputSpeechButtonProps) => {
  const [isListening, setIsListening] = useState(false)
  const [recognition, setRecognition] = useState<SpeechRecognition | null>(null)
  const recognitionRef = useRef<SpeechRecognition | null>(null)

  useEffect(() => {
    if (
      typeof window !== 'undefined' &&
      ('SpeechRecognition' in window || 'webkitSpeechRecognition' in window)
    ) {
      const SpeechRecognition =
        window.SpeechRecognition || window.webkitSpeechRecognition
      const speechRecognition = new SpeechRecognition()

      speechRecognition.continuous = true
      speechRecognition.interimResults = true
      speechRecognition.lang = 'en-US'

      speechRecognition.onstart = () => {
        setIsListening(true)
      }

      speechRecognition.onend = () => {
        setIsListening(false)
      }

      speechRecognition.onresult = (event) => {
        let finalTranscript = ''

        for (let index = 0; index < event.results.length; index++) {
          const result = event.results.item(index)
          if (result.isFinal) {
            finalTranscript += result[0]?.transcript ?? ''
          }
        }

        if (finalTranscript && textareaRef?.current) {
          const textarea = textareaRef.current
          const currentValue = textarea.value
          const newValue =
            currentValue + (currentValue ? ' ' : '') + finalTranscript

          textarea.value = newValue
          textarea.dispatchEvent(new Event('input', { bubbles: true }))
          onTranscriptionChange?.(newValue)
        }
      }

      speechRecognition.addEventListener('error', (event) => {
        // eslint-disable-next-line no-console
        console.error(
          'Speech recognition error:',
          (event as SpeechRecognitionErrorEvent).error
        )
        setIsListening(false)
      })

      recognitionRef.current = speechRecognition
      // eslint-disable-next-line react-hooks/set-state-in-effect
      setRecognition(speechRecognition)
    }

    return () => {
      if (recognitionRef.current) {
        recognitionRef.current.stop()
      }
    }
  }, [textareaRef, onTranscriptionChange])

  const toggleListening = useCallback(() => {
    if (!recognition) {
      return
    }

    if (isListening) {
      recognition.stop()
    } else {
      recognition.start()
    }
  }, [recognition, isListening])

  return (
    <PromptInputButton
      className={cn(
        'relative transition-all duration-200',
        isListening && 'bg-accent text-accent-foreground animate-pulse',
        className
      )}
      disabled={!recognition}
      onClick={toggleListening}
      {...props}
    >
      <MicIcon className='size-4' />
    </PromptInputButton>
  )
}

export type PromptInputModelSelectProps = ComponentProps<typeof Select>

export const PromptInputModelSelect = (props: PromptInputModelSelectProps) => (
  <Select {...props} />
)

export type PromptInputModelSelectTriggerProps = ComponentProps<
  typeof SelectTrigger
>

export const PromptInputModelSelectTrigger = ({
  className,
  size = 'sm',
  ...props
}: PromptInputModelSelectTriggerProps) => (
  <SelectTrigger
    className={cn(
      'text-muted-foreground border-none bg-transparent font-medium shadow-none transition-colors',
      'hover:bg-accent hover:text-foreground [&[aria-expanded="true"]]:bg-accent [&[aria-expanded="true"]]:text-foreground',
      className
    )}
    size={size}
    {...props}
  />
)

export type PromptInputModelSelectContentProps = ComponentProps<
  typeof SelectContent
>

export const PromptInputModelSelectContent = ({
  className,
  ...props
}: PromptInputModelSelectContentProps) => (
  <SelectContent className={cn(className)} {...props} />
)

export type PromptInputModelSelectItemProps = ComponentProps<typeof SelectItem>

export const PromptInputModelSelectItem = ({
  className,
  ...props
}: PromptInputModelSelectItemProps) => (
  <SelectItem className={cn(className)} {...props} />
)

export type PromptInputModelSelectValueProps = ComponentProps<
  typeof SelectValue
>

export const PromptInputModelSelectValue = ({
  className,
  ...props
}: PromptInputModelSelectValueProps) => (
  <SelectValue className={cn(className)} {...props} />
)

export type PromptInputHoverCardProps = ComponentProps<typeof HoverCard>

export const PromptInputHoverCard = (props: PromptInputHoverCardProps) => (
  <HoverCard {...props} />
)

export type PromptInputHoverCardTriggerProps = ComponentProps<
  typeof HoverCardTrigger
>

export const PromptInputHoverCardTrigger = ({
  delay = 0,
  closeDelay = 0,
  ...props
}: PromptInputHoverCardTriggerProps) => (
  <HoverCardTrigger delay={delay} closeDelay={closeDelay} {...props} />
)

export type PromptInputHoverCardContentProps = ComponentProps<
  typeof HoverCardContent
>

export const PromptInputHoverCardContent = ({
  align = 'start',
  ...props
}: PromptInputHoverCardContentProps) => (
  <HoverCardContent align={align} {...props} />
)

export type PromptInputTabsListProps = HTMLAttributes<HTMLDivElement>

export const PromptInputTabsList = ({
  className,
  ...props
}: PromptInputTabsListProps) => <div className={cn(className)} {...props} />

export type PromptInputTabProps = HTMLAttributes<HTMLDivElement>

export const PromptInputTab = ({
  className,
  ...props
}: PromptInputTabProps) => <div className={cn(className)} {...props} />

export type PromptInputTabLabelProps = HTMLAttributes<HTMLHeadingElement>

export const PromptInputTabLabel = ({
  className,
  ...props
}: PromptInputTabLabelProps) => (
  <h3
    className={cn(
      'text-muted-foreground mb-2 px-3 text-xs font-medium',
      className
    )}
    {...props}
  />
)

export type PromptInputTabBodyProps = HTMLAttributes<HTMLDivElement>

export const PromptInputTabBody = ({
  className,
  ...props
}: PromptInputTabBodyProps) => (
  <div className={cn('space-y-1', className)} {...props} />
)

export type PromptInputTabItemProps = HTMLAttributes<HTMLDivElement>

export const PromptInputTabItem = ({
  className,
  ...props
}: PromptInputTabItemProps) => (
  <div
    className={cn(
      'hover:bg-accent flex items-center gap-2 px-3 py-2 text-xs',
      className
    )}
    {...props}
  />
)

export type PromptInputCommandProps = ComponentProps<typeof Command>

export const PromptInputCommand = ({
  className,
  ...props
}: PromptInputCommandProps) => <Command className={cn(className)} {...props} />

export type PromptInputCommandInputProps = ComponentProps<typeof CommandInput>

export const PromptInputCommandInput = ({
  className,
  ...props
}: PromptInputCommandInputProps) => (
  <CommandInput className={cn(className)} {...props} />
)

export type PromptInputCommandListProps = ComponentProps<typeof CommandList>

export const PromptInputCommandList = ({
  className,
  ...props
}: PromptInputCommandListProps) => (
  <CommandList className={cn(className)} {...props} />
)

export type PromptInputCommandEmptyProps = ComponentProps<typeof CommandEmpty>

export const PromptInputCommandEmpty = ({
  className,
  ...props
}: PromptInputCommandEmptyProps) => (
  <CommandEmpty className={cn(className)} {...props} />
)

export type PromptInputCommandGroupProps = ComponentProps<typeof CommandGroup>

export const PromptInputCommandGroup = ({
  className,
  ...props
}: PromptInputCommandGroupProps) => (
  <CommandGroup className={cn(className)} {...props} />
)

export type PromptInputCommandItemProps = ComponentProps<typeof CommandItem>

export const PromptInputCommandItem = ({
  className,
  ...props
}: PromptInputCommandItemProps) => (
  <CommandItem className={cn(className)} {...props} />
)

export type PromptInputCommandSeparatorProps = ComponentProps<
  typeof CommandSeparator
>

export const PromptInputCommandSeparator = ({
  className,
  ...props
}: PromptInputCommandSeparatorProps) => (
  <CommandSeparator className={cn(className)} {...props} />
)
