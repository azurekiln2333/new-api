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
import { FolderPlusIcon, PlusIcon, UploadIcon } from 'lucide-react'
import { useRef, useState, type ChangeEvent } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { ScrollArea } from '@/components/ui/scroll-area'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'

import type { PlaygroundConversation, PlaygroundProject } from '../../types'
import { ConversationList } from './conversation-list'
import { ProjectNameDialog } from './project-name-dialog'

interface ConversationPanelProps {
  conversations: PlaygroundConversation[]
  projects: PlaygroundProject[]
  activeConversationId: string | null
  onSelect: (conversationId: string) => void
  onCreate: () => void
  onCreateInProject?: (projectId: string) => void
  onRename: (conversationId: string, title: string) => void
  onDelete: (conversationId: string) => void
  onArchive: (conversationId: string, archived: boolean) => void
  onMoveToProject: (conversationId: string, projectId: string | null) => void
  onCreateProject: (name: string) => void
  onRenameProject: (projectId: string, name: string) => void
  onDeleteProject: (projectId: string) => void
  onExport?: (conversationIds: string[]) => void
  onImport?: (file: File) => void
}

export function ConversationPanel(props: ConversationPanelProps) {
  const { t } = useTranslation()
  const [creatingProject, setCreatingProject] = useState(false)
  const fileInputRef = useRef<HTMLInputElement>(null)

  const handleFileChange = (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0]
    if (file) props.onImport?.(file)
    // Allow importing the same file again after a failure.
    event.target.value = ''
  }

  return (
    <div className='flex min-h-0 flex-1 flex-col'>
      <div className='flex items-center px-3 py-2'>
        <h2 className='truncate text-sm font-medium'>{t('Chats')}</h2>
      </div>

      <div className='flex shrink-0 items-center gap-1.5 px-2 pb-2'>
        <Button
          className='min-w-0 flex-1 justify-start gap-1.5'
          size='sm'
          type='button'
          variant='outline'
          onClick={() => props.onCreate()}
        >
          <PlusIcon aria-hidden='true' data-icon='inline-start' />
          <span className='truncate'>{t('New chat')}</span>
        </Button>
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                aria-label={t('New project')}
                className='shrink-0'
                size='icon-sm'
                type='button'
                variant='outline'
                onClick={() => setCreatingProject(true)}
              >
                <FolderPlusIcon className='size-4' />
              </Button>
            }
          />
          <TooltipContent>
            <p>{t('New project')}</p>
          </TooltipContent>
        </Tooltip>
        {props.onImport ? (
          <Tooltip>
            <TooltipTrigger
              render={
                <Button
                  aria-label={t('Import chats')}
                  className='shrink-0'
                  size='icon-sm'
                  type='button'
                  variant='outline'
                  onClick={() => fileInputRef.current?.click()}
                >
                  <UploadIcon className='size-4' />
                </Button>
              }
            />
            <TooltipContent>
              <p>{t('Import chats')}</p>
            </TooltipContent>
          </Tooltip>
        ) : null}
        <input
          ref={fileInputRef}
          accept='.zip,.json,application/zip,application/json'
          className='hidden'
          type='file'
          onChange={handleFileChange}
        />
      </div>

      <ScrollArea className='min-h-0 flex-1'>
        <div className='px-2 pb-3'>
          <ConversationList
            activeConversationId={props.activeConversationId}
            conversations={props.conversations}
            projects={props.projects}
            onArchive={props.onArchive}
            onCreateInProject={props.onCreateInProject}
            onDelete={props.onDelete}
            onDeleteProject={props.onDeleteProject}
            onExport={props.onExport}
            onMoveToProject={props.onMoveToProject}
            onRename={props.onRename}
            onRenameProject={props.onRenameProject}
            onSelect={props.onSelect}
          />
        </div>
      </ScrollArea>

      <ProjectNameDialog
        initialName=''
        open={creatingProject}
        onConfirm={props.onCreateProject}
        onOpenChange={setCreatingProject}
      />
    </div>
  )
}
