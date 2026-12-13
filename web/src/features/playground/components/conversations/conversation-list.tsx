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
  ChevronDownIcon,
  DownloadIcon,
  FolderIcon,
  MoreHorizontalIcon,
  PencilIcon,
  PlusIcon,
  Trash2Icon,
} from 'lucide-react'
import { useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { cn } from '@/lib/utils'

import {
  groupConversationsByProject,
  sortConversationsByRecency,
} from '../../lib'
import type { PlaygroundConversation, PlaygroundProject } from '../../types'
import { ConversationListItem } from './conversation-list-item'
import { ConversationRenameDialog } from './conversation-rename-dialog'
import { ProjectNameDialog } from './project-name-dialog'

interface ConversationListProps {
  conversations: PlaygroundConversation[]
  projects: PlaygroundProject[]
  activeConversationId: string | null
  onSelect: (conversationId: string) => void
  onCreateInProject?: (projectId: string) => void
  onRename: (conversationId: string, title: string) => void
  onDelete: (conversationId: string) => void
  onArchive: (conversationId: string, archived: boolean) => void
  onMoveToProject: (conversationId: string, projectId: string | null) => void
  onRenameProject: (projectId: string, name: string) => void
  onDeleteProject: (projectId: string) => void
  onExport?: (conversationIds: string[]) => void
}

export function ConversationList(props: ConversationListProps) {
  const { t } = useTranslation()
  const [renamingId, setRenamingId] = useState<string | null>(null)
  const [deletingId, setDeletingId] = useState<string | null>(null)
  const [archivedOpen, setArchivedOpen] = useState(false)
  const [selectedIds, setSelectedIds] = useState<ReadonlySet<string>>(
    () => new Set()
  )
  const [collapsedProjectIds, setCollapsedProjectIds] = useState<
    ReadonlySet<string>
  >(() => new Set())
  const [renamingProjectId, setRenamingProjectId] = useState<string | null>(
    null
  )
  const [deletingProjectId, setDeletingProjectId] = useState<string | null>(
    null
  )
  const creatingFromProjectMenuRef = useRef<string | null>(null)

  const openConversations = useMemo(
    () =>
      sortConversationsByRecency(
        props.conversations.filter((conversation) => !conversation.archived)
      ),
    [props.conversations]
  )
  const archivedConversations = useMemo(
    () =>
      sortConversationsByRecency(
        props.conversations.filter((conversation) => conversation.archived)
      ),
    [props.conversations]
  )
  const openGroups = useMemo(
    () => groupConversationsByProject(openConversations, props.projects),
    [openConversations, props.projects]
  )

  const renamingProject = props.projects.find(
    (project) => project.id === renamingProjectId
  )
  const deletingProject = props.projects.find(
    (project) => project.id === deletingProjectId
  )

  const renamingConversation = props.conversations.find(
    (conversation) => conversation.id === renamingId
  )
  const deletingConversation = props.conversations.find(
    (conversation) => conversation.id === deletingId
  )

  const selectedConversations = props.conversations.filter((conversation) =>
    selectedIds.has(conversation.id)
  )

  const setConversationSelected = (id: string, checked: boolean): void => {
    setSelectedIds((current) => {
      const next = new Set(current)
      if (checked) {
        next.add(id)
      } else {
        next.delete(id)
      }
      return next
    })
  }

  const exportConversations = (ids: string[]): void => {
    if (ids.length === 0) return
    try {
      props.onExport?.(ids)
    } catch {
      toast.error(t('Operation failed'))
    }
  }

  // A new chat inside a project must be visible immediately, so un-collapse it
  // before handing the request up.
  const createInProject = (projectId: string): void => {
    setCollapsedProjectIds((current) => {
      if (!current.has(projectId)) return current
      const next = new Set(current)
      next.delete(projectId)
      return next
    })
    props.onCreateInProject?.(projectId)
  }

  return (
    <div className='flex flex-col gap-0.5'>
      {props.onExport ? (
        <div className='mb-2 flex flex-col gap-1'>
          <Button
            className='h-auto min-h-7 justify-start text-start whitespace-normal'
            disabled={selectedConversations.length === 0}
            size='sm'
            type='button'
            variant='outline'
            onClick={() => {
              exportConversations(selectedConversations.map((item) => item.id))
            }}
          >
            <DownloadIcon aria-hidden='true' />
            {t('Export selected chats')}
          </Button>
          {selectedConversations.length > 0 ? (
            <Button
              size='sm'
              type='button'
              variant='ghost'
              onClick={() => setSelectedIds(new Set())}
            >
              {t('Clear selection')}
            </Button>
          ) : null}
        </div>
      ) : null}
      {props.conversations.length === 0 ? (
        <p className='text-muted-foreground px-2 py-6 text-center text-xs'>
          {t('No chats yet')}
        </p>
      ) : null}
      {openGroups.map((group) => {
        if (group.projectId === null) {
          return (
            <div className='flex flex-col gap-0.5' key='ungrouped'>
              {group.conversations.map((conversation) => (
                <ConversationListItem
                  key={conversation.id}
                  active={conversation.id === props.activeConversationId}
                  conversation={conversation}
                  projects={props.projects}
                  onDelete={() => setDeletingId(conversation.id)}
                  onMoveToProject={(projectId) =>
                    props.onMoveToProject(conversation.id, projectId)
                  }
                  checked={selectedIds.has(conversation.id)}
                  onCheckedChange={
                    props.onExport
                      ? (checked) =>
                          setConversationSelected(conversation.id, checked)
                      : undefined
                  }
                  onRename={() => setRenamingId(conversation.id)}
                  onSelect={() => props.onSelect(conversation.id)}
                  onToggleArchive={() => props.onArchive(conversation.id, true)}
                />
              ))}
            </div>
          )
        }

        const projectId = group.projectId
        const isOpen = !collapsedProjectIds.has(projectId)

        return (
          <Collapsible
            className='mt-1'
            key={projectId}
            open={isOpen}
            onOpenChange={(open) => {
              setCollapsedProjectIds((currentIds) => {
                const nextIds = new Set(currentIds)
                if (open) {
                  nextIds.delete(projectId)
                } else {
                  nextIds.add(projectId)
                }
                return nextIds
              })
            }}
          >
            <div className='group/project hover:bg-accent/40 flex items-center gap-0.5 rounded-md px-1'>
              <CollapsibleTrigger
                render={<button type='button' />}
                className='text-muted-foreground hover:text-foreground flex min-w-0 flex-1 cursor-pointer items-center gap-1 rounded-md px-1 py-1.5 text-xs'
              >
                <ChevronDownIcon
                  className={cn(
                    'size-3.5 shrink-0 transition-transform',
                    !isOpen && '-rotate-90'
                  )}
                />
                <FolderIcon className='size-3.5 shrink-0' />
                <span className='truncate font-medium'>{group.name}</span>
                <span className='ms-auto shrink-0 tabular-nums'>
                  {group.conversations.length}
                </span>
              </CollapsibleTrigger>
              {props.onCreateInProject ? (
                <Button
                  aria-label={t('New chat')}
                  className='size-7 shrink-0 opacity-0 group-hover/project:opacity-100 focus-visible:opacity-100'
                  size='icon-sm'
                  type='button'
                  variant='ghost'
                  onClick={() => createInProject(projectId)}
                >
                  <PlusIcon className='size-4' />
                </Button>
              ) : null}
              <DropdownMenu>
                <DropdownMenuTrigger
                  render={
                    <Button
                      className='size-7 shrink-0 opacity-0 group-hover/project:opacity-100 focus-visible:opacity-100 aria-expanded:opacity-100'
                      size='icon'
                      type='button'
                      variant='ghost'
                    />
                  }
                >
                  <MoreHorizontalIcon className='size-4' />
                  <span className='sr-only'>{t('More options')}</span>
                </DropdownMenuTrigger>
                <DropdownMenuContent
                  align='end'
                  className='w-40'
                  finalFocus={() => {
                    if (creatingFromProjectMenuRef.current === projectId) {
                      creatingFromProjectMenuRef.current = null
                      // The Playground action focuses the new chat composer.
                      // Do not return focus to this closing menu's trigger.
                      return false
                    }
                    return true
                  }}
                >
                  <DropdownMenuGroup>
                    {props.onCreateInProject ? (
                      <DropdownMenuItem
                        onClick={() => {
                          creatingFromProjectMenuRef.current = projectId
                          createInProject(projectId)
                        }}
                      >
                        <PlusIcon aria-hidden='true' />
                        {t('New chat')}
                      </DropdownMenuItem>
                    ) : null}
                    {props.onExport ? (
                      <DropdownMenuItem
                        disabled={
                          !props.conversations.some(
                            (item) => item.projectId === projectId
                          )
                        }
                        onClick={() =>
                          exportConversations(
                            props.conversations
                              .filter((item) => item.projectId === projectId)
                              .map((item) => item.id)
                          )
                        }
                      >
                        <DownloadIcon aria-hidden='true' />
                        {t('Export project')}
                      </DropdownMenuItem>
                    ) : null}
                    <DropdownMenuItem
                      onClick={() => setRenamingProjectId(projectId)}
                    >
                      <PencilIcon />
                      {t('Rename')}
                    </DropdownMenuItem>
                    <DropdownMenuItem
                      variant='destructive'
                      onClick={() => setDeletingProjectId(projectId)}
                    >
                      <Trash2Icon />
                      {t('Delete')}
                    </DropdownMenuItem>
                  </DropdownMenuGroup>
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
            <CollapsibleContent className='mt-0.5 flex flex-col gap-0.5 ps-3'>
              {group.conversations.map((conversation) => (
                <ConversationListItem
                  key={conversation.id}
                  active={conversation.id === props.activeConversationId}
                  conversation={conversation}
                  projects={props.projects}
                  onDelete={() => setDeletingId(conversation.id)}
                  onMoveToProject={(nextProjectId) =>
                    props.onMoveToProject(conversation.id, nextProjectId)
                  }
                  checked={selectedIds.has(conversation.id)}
                  onCheckedChange={
                    props.onExport
                      ? (checked) =>
                          setConversationSelected(conversation.id, checked)
                      : undefined
                  }
                  onRename={() => setRenamingId(conversation.id)}
                  onSelect={() => props.onSelect(conversation.id)}
                  onToggleArchive={() => props.onArchive(conversation.id, true)}
                />
              ))}
            </CollapsibleContent>
          </Collapsible>
        )
      })}

      {archivedConversations.length > 0 ? (
        <Collapsible
          className='mt-2'
          open={archivedOpen}
          onOpenChange={setArchivedOpen}
        >
          <CollapsibleTrigger
            render={<button type='button' />}
            className='text-muted-foreground hover:text-foreground flex w-full cursor-pointer items-center gap-1 rounded-md px-2 py-1.5 text-xs'
          >
            <ChevronDownIcon
              className={cn(
                'size-3.5 transition-transform',
                !archivedOpen && '-rotate-90'
              )}
            />
            <span>{t('Archived')}</span>
            <span className='ms-auto tabular-nums'>
              {archivedConversations.length}
            </span>
          </CollapsibleTrigger>
          <CollapsibleContent className='mt-0.5 flex flex-col gap-0.5'>
            {archivedConversations.map((conversation) => (
              <ConversationListItem
                key={conversation.id}
                active={conversation.id === props.activeConversationId}
                conversation={conversation}
                projects={props.projects}
                onDelete={() => setDeletingId(conversation.id)}
                onMoveToProject={(projectId) =>
                  props.onMoveToProject(conversation.id, projectId)
                }
                checked={selectedIds.has(conversation.id)}
                onCheckedChange={
                  props.onExport
                    ? (checked) =>
                        setConversationSelected(conversation.id, checked)
                    : undefined
                }
                onRename={() => setRenamingId(conversation.id)}
                onSelect={() => props.onSelect(conversation.id)}
                onToggleArchive={() => props.onArchive(conversation.id, false)}
              />
            ))}
          </CollapsibleContent>
        </Collapsible>
      ) : null}

      <ConversationRenameDialog
        initialTitle={renamingConversation?.title ?? ''}
        open={renamingConversation !== undefined}
        onConfirm={(title) => {
          if (!renamingConversation) return
          props.onRename(renamingConversation.id, title)
        }}
        onOpenChange={(open) => {
          if (!open) setRenamingId(null)
        }}
      />

      <ConfirmDialog
        destructive
        open={deletingConversation !== undefined}
        onOpenChange={(open) => {
          if (!open) setDeletingId(null)
        }}
        title={t('Delete chat?')}
        desc={t(
          'This chat will be permanently deleted. This cannot be undone.'
        )}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (!deletingConversation) return
          props.onDelete(deletingConversation.id)
          setDeletingId(null)
        }}
      />

      <ProjectNameDialog
        initialName={renamingProject?.name ?? ''}
        open={renamingProject !== undefined}
        onConfirm={(name) => {
          if (!renamingProject) return
          props.onRenameProject(renamingProject.id, name)
        }}
        onOpenChange={(open) => {
          if (!open) setRenamingProjectId(null)
        }}
      />

      <ConfirmDialog
        destructive
        open={deletingProject !== undefined}
        onOpenChange={(open) => {
          if (!open) setDeletingProjectId(null)
        }}
        title={t('Delete project?')}
        desc={t(
          'Chats in this project will be moved to Ungrouped instead of being deleted.'
        )}
        confirmText={t('Delete')}
        handleConfirm={() => {
          if (!deletingProject) return
          props.onDeleteProject(deletingProject.id)
          setDeletingProjectId(null)
        }}
      />
    </div>
  )
}
