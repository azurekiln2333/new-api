import { Plus, X } from 'lucide-react'
import { useEffect, useId, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

import {
  GROUP_NAME_MAX_LENGTH,
  TAGS_MAX_COUNT,
  TAG_MAX_LENGTH,
  validateTagItems,
} from '../lib/account-metadata'
import type { AccountMetadataPatch } from '../types'

export type MetadataEditMode = 'group' | 'tags'

let tagKeySeed = 0

function makeTagItem(value: string): TagItem {
  tagKeySeed += 1
  return { key: `tag-${tagKeySeed}`, value }
}

interface TagItem {
  key: string
  value: string
}

function toTagItems(values: string[]): TagItem[] {
  return values.map((value) => makeTagItem(value))
}

export interface AccountsMetadataDialogProps {
  mode: MetadataEditMode
  /** Number of rows the change applies to. */
  count: number
  /** Current group/tags when editing a single row; empty for batch. */
  initialGroup?: string
  initialTags?: string[]
  isPending: boolean
  onClose: () => void
  onSubmit: (patch: AccountMetadataPatch) => void
}

export function AccountsMetadataDialog(props: AccountsMetadataDialogProps) {
  const { t } = useTranslation()
  const groupId = useId()
  const tagsId = useId()
  const [group, setGroup] = useState(props.initialGroup ?? '')
  // Tags are edited as individual items so a tag containing a comma or a
  // newline round-trips unchanged; there is no delimiter splitting.
  const [tagItems, setTagItems] = useState<TagItem[]>(() =>
    toTagItems(props.initialTags ?? [])
  )
  const [error, setError] = useState('')
  // Removing a tag keeps keyboard focus on the button that now occupies the
  // vacated slot, or on Add tag when the list became empty.
  const pendingFocus = useRef<number | null>(null)

  useEffect(() => {
    if (props.mode === 'group') setGroup(props.initialGroup ?? '')
    if (props.mode === 'tags') setTagItems(toTagItems(props.initialTags ?? []))
  }, [props.initialGroup, props.initialTags, props.mode])

  useEffect(() => {
    const target = pendingFocus.current
    if (target === null) return
    pendingFocus.current = null
    const container = document.getElementById(tagsId)
    if (!container) return
    const buttons = [
      ...container.querySelectorAll<HTMLButtonElement>(
        'button[data-tag-remove]'
      ),
    ]
    if (target === -1) {
      container
        .querySelector<HTMLButtonElement>('button[data-tag-add]')
        ?.focus()
      return
    }
    buttons.at(target)?.focus()
  }, [tagItems, tagsId])

  const handleRemoveTag = (index: number) => {
    const next = tagItems.filter((_, i) => i !== index)
    pendingFocus.current =
      next.length === 0 ? -1 : Math.min(index, next.length - 1)
    setTagItems(next)
  }

  const handleAddTag = () => {
    setTagItems([...tagItems, makeTagItem('')])
  }

  const submit = () => {
    if (props.mode === 'group') {
      const value = group.trim()
      if ([...value].length > GROUP_NAME_MAX_LENGTH) {
        setError(
          t('Group name must be at most {{count}} characters', {
            count: GROUP_NAME_MAX_LENGTH,
          })
        )
        return
      }
      setError('')
      // Explicit empty string clears the group; omitted fields are never sent.
      props.onSubmit({ group_name: value })
      return
    }
    const parsed = validateTagItems(tagItems.map((item) => item.value))
    if (!parsed.ok) {
      if (parsed.reason === 'too_many') {
        setError(
          t('At most {{count}} tags are allowed', {
            count: TAGS_MAX_COUNT,
          })
        )
      } else if (parsed.reason === 'duplicate') {
        setError(t('Tags must be unique'))
      } else {
        setError(
          t('Each tag must be at most {{count}} characters', {
            count: TAG_MAX_LENGTH,
          })
        )
      }
      return
    }
    setError('')
    // An explicit empty list clears tags.
    props.onSubmit({ tags: parsed.tags })
  }

  return (
    <Dialog
      open
      title={props.mode === 'group' ? t('Change group') : t('Edit tags')}
      onOpenChange={(open) => {
        if (!open && !props.isPending) props.onClose()
      }}
      footer={
        <>
          <Button
            variant='outline'
            disabled={props.isPending}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button disabled={props.isPending} onClick={submit}>
            {t('Save changes')}
          </Button>
        </>
      }
    >
      <div className='space-y-3'>
        {props.count > 1 && (
          <p className='text-muted-foreground text-sm'>
            {t('Applies to {{count}} selected accounts.', {
              count: props.count,
            })}
          </p>
        )}
        {props.mode === 'group' ? (
          <>
            <Label htmlFor={groupId}>{t('Group name')}</Label>
            <Input
              id={groupId}
              autoComplete='off'
              disabled={props.isPending}
              value={group}
              onChange={(event) => setGroup(event.target.value)}
              placeholder={t('Group name')}
            />
            <p className='text-muted-foreground text-xs'>
              {t('Leave empty to clear the group.')}
            </p>
          </>
        ) : (
          <>
            <Label htmlFor={tagsId}>{t('Tags')}</Label>
            <div id={tagsId} className='space-y-2'>
              {tagItems.map((item, index) => (
                <div key={item.key} className='flex items-start gap-1'>
                  <Textarea
                    aria-label={t('Tag item {{index}}', { index: index + 1 })}
                    placeholder={t('Tag')}
                    autoComplete='off'
                    rows={1}
                    disabled={props.isPending}
                    value={item.value}
                    onChange={(event) => {
                      const next = [...tagItems]
                      next[index] = {
                        ...next[index],
                        value: event.target.value,
                      }
                      setTagItems(next)
                    }}
                  />
                  <Button
                    size='sm'
                    variant='ghost'
                    data-tag-remove
                    aria-label={t('Remove tag item {{index}}', {
                      index: index + 1,
                    })}
                    disabled={props.isPending}
                    onClick={() => handleRemoveTag(index)}
                  >
                    <X className='size-4' aria-hidden />
                  </Button>
                </div>
              ))}
              <Button
                size='sm'
                variant='outline'
                data-tag-add
                disabled={props.isPending || tagItems.length >= TAGS_MAX_COUNT}
                onClick={handleAddTag}
              >
                <Plus className='size-4' aria-hidden />
                {t('Add tag')}
              </Button>
            </div>
            <p className='text-muted-foreground text-xs'>
              {t(
                'One tag per item. Click Add tag to add another; remove all items to clear every tag.'
              )}
            </p>
          </>
        )}
        {error && (
          <p role='alert' className='text-destructive text-sm'>
            {error}
          </p>
        )}
      </div>
    </Dialog>
  )
}
