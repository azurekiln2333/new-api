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
import { useRef } from 'react'
import { useTranslation } from 'react-i18next'

import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'

export interface ClashSource {
  name: string
  kind: 'file' | 'url'
  url: string
  /** Content of the file, or the pasted text. */
  yaml: string
  /** Empty for pasted text. */
  fileName: string
}

/** The server refuses anything larger. */
export const MAX_YAML_BYTES = 5 * 1024 * 1024

/** First step of an import: the name and where the content comes from. */
export function ClashImportSource(props: {
  source: ClashSource
  onChange: (change: Partial<ClashSource>) => void
  onError: (message: string) => void
}) {
  const { t } = useTranslation()
  const source = props.source
  // Reading a file takes a moment; a newer choice or typed text wins.
  const reading = useRef(0)

  const readFile = async (file: File | undefined) => {
    const version = ++reading.current
    props.onError('')
    props.onChange({ fileName: file?.name ?? '', yaml: '' })
    if (!file) return
    if (file.size > MAX_YAML_BYTES) {
      props.onError(t('The subscription is too large'))
      return
    }
    try {
      const yaml = await file.text()
      if (reading.current === version) props.onChange({ yaml })
    } catch {
      if (reading.current === version) {
        props.onError(t('Failed to read the file'))
      }
    }
  }

  return (
    <>
      <div className='space-y-2'>
        <Label htmlFor='clash-subscription-name'>{t('Name')}</Label>
        <Input
          id='clash-subscription-name'
          value={source.name}
          onChange={(event) => props.onChange({ name: event.target.value })}
          required
          maxLength={100}
        />
      </div>
      <Tabs
        value={source.kind}
        onValueChange={(value) => {
          props.onError('')
          props.onChange({ kind: value === 'url' ? 'url' : 'file' })
        }}
      >
        <TabsList>
          <TabsTrigger value='file'>{t('Upload a file')}</TabsTrigger>
          <TabsTrigger value='url'>{t('Use a URL')}</TabsTrigger>
        </TabsList>
        <TabsContent value='file' className='space-y-3 pt-3'>
          <div className='space-y-2'>
            <Label htmlFor='clash-file'>{t('Subscription file')}</Label>
            <Input
              id='clash-file'
              type='file'
              accept='.yaml,.yml,application/yaml,text/yaml'
              onChange={(event) =>
                void readFile(event.currentTarget.files?.[0])
              }
            />
          </div>
          <p className='text-muted-foreground text-xs'>
            {source.fileName ||
              t('Select a YAML subscription file or paste its contents.')}
          </p>
          <div className='space-y-2'>
            <Label htmlFor='clash-yaml'>{t('Paste subscription YAML')}</Label>
            <Textarea
              id='clash-yaml'
              value={source.fileName ? '' : source.yaml}
              onChange={(event) => {
                reading.current++
                props.onError('')
                props.onChange({ fileName: '', yaml: event.target.value })
              }}
              rows={8}
              maxLength={MAX_YAML_BYTES}
            />
          </div>
        </TabsContent>
        <TabsContent value='url' className='space-y-2 pt-3'>
          <Label htmlFor='clash-url'>{t('Source URL')}</Label>
          <Input
            id='clash-url'
            type='url'
            value={source.url}
            onChange={(event) => props.onChange({ url: event.target.value })}
            placeholder='https://…'
            required
          />
        </TabsContent>
      </Tabs>
    </>
  )
}
