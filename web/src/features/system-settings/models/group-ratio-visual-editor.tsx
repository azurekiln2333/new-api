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
import { useMutation } from '@tanstack/react-query'
import {
  AlertTriangle,
  ChevronDown,
  ChevronUp,
  Search,
  X,
  Info,
  Plus,
  Trash2,
} from 'lucide-react'
import { Reorder } from 'motion/react'
import {
  useState,
  useMemo,
  useEffect,
  useCallback,
  useRef,
  memo,
  type ReactNode,
} from 'react'
import { useTranslation } from 'react-i18next'

import { AutoGroupOrderItem } from '@/components/auto-group-order-item'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { StaticRowActions } from '@/components/data-table/static/static-row-actions'
import { Dialog } from '@/components/dialog'
import {
  sideDrawerContentClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { EmptyState } from '@/components/empty-state'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Combobox } from '@/components/ui/combobox'
import { Input } from '@/components/ui/input'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
} from '@/components/ui/input-group'
import { Label } from '@/components/ui/label'
import { Separator } from '@/components/ui/separator'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { toIntlLocale } from '@/i18n/languages'
import { api } from '@/lib/api'
import { formatNumber } from '@/lib/format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { safeJsonParse } from '../utils/json-parser'
import { GroupSpecialUsableRulesEditor } from './group-special-usable-editor'
import { normalizeJsonString } from './utils'

export type GroupSettingsSection =
  | 'pricing'
  | 'overrides'
  | 'visibility'
  | 'auto'

type GroupRatioVisualEditorProps = {
  section: GroupSettingsSection
  onSectionChange: (section: GroupSettingsSection) => void
  defaultUseAutoGroupField: ReactNode
  groupRatio: string
  topupGroupRatio: string
  userUsableGroups: string
  groupDescriptions?: string
  groupLevels?: string
  groupGroupRatio: string
  autoGroups: string
  maxTokenAutoGroupsField: ReactNode
  groupSpecialUsableGroup: string
  // Saved labels, so a preview keeps the values its draft omits.
  savedUserUsableGroups?: string
  onChange: (field: string, value: string) => void
}

type GroupPricingRow = {
  _id: string
  name: string
  ratio: string
  topupRatio: string
  selectable: boolean
  description: string
}

type GroupPricingSources = {
  groupRatio: string
  userUsableGroups: string
  topupGroupRatio: string
  groupDescriptions: string
  groupLevels: string
}

type GroupPricingPayload = {
  GroupRatio: string
  UserUsableGroups: string
  TopupGroupRatio: string
  GroupDescriptions: string
  GroupLevels: string
}

type RegistryEntry = {
  name: string
  ratio: number
}

const sectionCardClassName = 'min-w-0 shadow-none'
const sectionHeaderClassName = 'gap-2 border-b'

let groupPricingIdCounter = 0
function createGroupPricingId() {
  groupPricingIdCounter += 1
  return `gpr_${groupPricingIdCounter}`
}

function normalizeRatio(value: unknown): number {
  const parsed = Number(value)
  return Number.isFinite(parsed) ? parsed : 1
}

function parseRatioMap(value: string): Record<string, number> {
  const parsed = safeJsonParse<Record<string, unknown>>(value, {
    fallback: {},
    silent: true,
  })
  const map: Record<string, number> = {}
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return map
  for (const [name, ratio] of Object.entries(parsed)) {
    if (typeof ratio === 'number') {
      map[name] = ratio
      continue
    }
    // Older drafts stored ratios as numeric strings; keep accepting them.
    if (typeof ratio === 'string' && ratio.trim() !== '') {
      const parsedRatio = Number(ratio)
      if (Number.isFinite(parsedRatio)) map[name] = parsedRatio
    }
  }
  return map
}

// Draft JSON can hold a non-string unit for a key (for example "vip": 1 or
// "vip": null). Such entries are skipped here so one bad draft value never
// breaks rendering; save validation still rejects the draft.
function parseUsableMap(value: string): Record<string, string> {
  const parsed = safeJsonParse<Record<string, unknown>>(value, {
    fallback: {},
    silent: true,
  })
  const map: Record<string, string> = {}
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return map
  for (const [name, label] of Object.entries(parsed)) {
    if (typeof label === 'string') map[name] = label
  }
  return map
}

function parseNestedRatioMap(
  value: string
): Record<string, Record<string, number>> {
  return (
    safeJsonParse<Record<string, Record<string, number>>>(value, {
      fallback: {},
      silent: true,
    }) ?? {}
  )
}

function parseLevelMap(value: string): Record<string, number> {
  const parsed = safeJsonParse<Record<string, unknown>>(value, {
    fallback: {},
    silent: true,
  })
  const map: Record<string, number> = {}
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return map
  for (const [name, level] of Object.entries(parsed)) {
    if (typeof level === 'number') map[name] = level
  }
  return map
}

// Rows follow the stored levels ascending; groups without a level keep their
// relative order after ranked groups, and `auto` always comes last because it
// cannot carry a level.
function buildGroupPricingRows(
  sources: GroupPricingSources
): GroupPricingRow[] {
  const ratioMap = parseRatioMap(sources.groupRatio)
  const usableMap = parseUsableMap(sources.userUsableGroups)
  const topupMap = parseRatioMap(sources.topupGroupRatio)
  const descriptionMap = parseUsableMap(sources.groupDescriptions)
  const levelMap = parseLevelMap(sources.groupLevels)
  const names = new Set([
    ...Object.keys(ratioMap),
    ...Object.keys(usableMap),
    ...Object.keys(topupMap),
  ])
  const rank = (name: string) => {
    if (name === 'auto') return Number.MAX_SAFE_INTEGER
    const level = levelMap[name]
    return Number.isFinite(level) ? level : Number.MAX_SAFE_INTEGER - 1
  }

  return [...names]
    .sort((a, b) => rank(a) - rank(b))
    .map((name) => ({
      _id: createGroupPricingId(),
      name,
      ratio: String(normalizeRatio(ratioMap[name])),
      topupRatio: Object.hasOwn(topupMap, name) ? String(topupMap[name]) : '',
      selectable: Object.hasOwn(usableMap, name),
      description: String(descriptionMap[name] ?? usableMap[name] ?? ''),
    }))
}

// The description column always writes GroupDescriptions, which takes
// precedence at runtime. The stored UserUsableGroups label is kept as written
// so unchecking and rechecking a grant never rewrites it, and descriptions for
// groups that are not in the table are preserved. An existing independent
// description stays independent even when its text equals the stored label,
// because the two options are applied in different order at runtime.
function serializeGroupPricingRows(
  rows: GroupPricingRow[],
  sources: GroupPricingSources,
  levels: Record<string, number>
): GroupPricingPayload {
  const ratioMap = parseRatioMap(sources.groupRatio)
  const usableMap = parseUsableMap(sources.userUsableGroups)
  const topupMap = parseRatioMap(sources.topupGroupRatio)
  const descriptionMap = parseUsableMap(sources.groupDescriptions)
  const rowByName = new Map<string, GroupPricingRow>()
  for (const row of rows) {
    const name = row.name.trim()
    if (name && !rowByName.has(name)) rowByName.set(name, row)
  }

  // Removed and renamed rows drop their stored key. Surviving keys keep the
  // saved order, and names the table added follow in table order, so editing
  // one field never reorders an option that did not change.
  const orderedNames = (stored: Record<string, unknown>) => [
    ...Object.keys(stored).filter((name) => rowByName.has(name)),
    ...[...rowByName.keys()].filter((name) => !Object.hasOwn(stored, name)),
  ]

  const groupRatio: Record<string, number> = {}
  for (const name of orderedNames(ratioMap)) {
    groupRatio[name] = normalizeRatio(
      rowByName.get(name)?.ratio ?? ratioMap[name]
    )
  }

  const userUsableGroups: Record<string, string> = {}
  for (const name of orderedNames(usableMap)) {
    const row = rowByName.get(name)
    if (row && !row.selectable) continue
    userUsableGroups[name] = usableMap[name] ?? row?.description ?? ''
  }

  const topupGroupRatio: Record<string, number> = {}
  for (const name of orderedNames(topupMap)) {
    const row = rowByName.get(name)
    const value = Number(row?.topupRatio ?? topupMap[name])
    if (!Number.isFinite(value)) continue
    if (row && row.topupRatio.trim() === '') continue
    topupGroupRatio[name] = value
  }

  const groupDescriptions: Record<string, string> = {}
  for (const [name, description] of Object.entries(descriptionMap)) {
    if (!rowByName.has(name)) groupDescriptions[name] = description
  }
  for (const [name, row] of rowByName) {
    if (row.description.trim() === '') continue
    const storedDescription = descriptionMap[name]
    const storedLabel = usableMap[name]
    // An existing independent description is always written back as-is, even
    // when its text equals the stored legacy label, because the runtime applies
    // special rules between the two options.
    if (storedDescription !== undefined) {
      groupDescriptions[name] = row.description
      continue
    }
    // No independent description exists for this group yet. A description that
    // equals the stored legacy label is not duplicated while the grant keeps
    // that label; once the grant is removed the label is gone, so the text is
    // saved as an independent description to keep the visible label.
    if (row.selectable && row.description === storedLabel) continue
    groupDescriptions[name] = row.description
  }

  return {
    GroupRatio: JSON.stringify(groupRatio, null, 2),
    UserUsableGroups: JSON.stringify(userUsableGroups, null, 2),
    TopupGroupRatio: JSON.stringify(topupGroupRatio, null, 2),
    GroupDescriptions: JSON.stringify(groupDescriptions, null, 2),
    GroupLevels: JSON.stringify(levels, null, 2),
  }
}

function pricingSignature(sources: GroupPricingSources): string {
  return JSON.stringify({
    groupRatio: parseRatioMap(sources.groupRatio),
    userUsableGroups: parseUsableMap(sources.userUsableGroups),
    topupGroupRatio: parseRatioMap(sources.topupGroupRatio),
    groupDescriptions: parseUsableMap(sources.groupDescriptions),
    groupLevels: parseLevelMap(sources.groupLevels),
  })
}

// An explicit reorder makes the table order authoritative: levels become 1..N
// while ranks for groups outside the table are preserved.
function reindexLevels(
  rows: GroupPricingRow[],
  stored: Record<string, number>
): Record<string, number> {
  const levels: Record<string, number> = {}
  const ranked = new Set<string>()
  let position = 0
  for (const row of rows) {
    const name = row.name.trim()
    if (!name) continue
    ranked.add(name)
    if (name === 'auto') continue
    position += 1
    levels[name] = position
  }
  for (const [name, level] of Object.entries(stored)) {
    if (!ranked.has(name) && name !== 'auto') levels[name] = level
  }
  return levels
}

function UnknownGroupBadge() {
  const { t } = useTranslation()
  return (
    <StatusBadge variant='danger' copyable={false}>
      <AlertTriangle className='mr-1 h-3 w-3' />
      {t('Not in pricing table')}
    </StatusBadge>
  )
}

type GroupNameSelectProps = {
  options: string[]
  value: string | null
  placeholder: string
  onValueChange: (value: string) => void
  className?: string
}

function GroupNameSelect(props: GroupNameSelectProps) {
  const options = useMemo(() => {
    if (props.value && !props.options.includes(props.value)) {
      return [props.value, ...props.options]
    }
    return props.options
  }, [props.options, props.value])

  return (
    <Combobox
      options={options.map((name) => ({ value: name, label: name }))}
      value={props.value}
      onValueChange={(value) => {
        if (value) props.onValueChange(value)
      }}
      className={props.className ?? 'w-48'}
      placeholder={props.placeholder}
      aria-label={props.placeholder}
    />
  )
}

export const GroupRatioVisualEditor = memo(function GroupRatioVisualEditor({
  section,
  onSectionChange,
  defaultUseAutoGroupField,
  groupRatio,
  topupGroupRatio,
  userUsableGroups,
  groupDescriptions = '{}',
  groupLevels = '{}',
  groupGroupRatio,
  autoGroups,
  maxTokenAutoGroupsField,
  groupSpecialUsableGroup,
  savedUserUsableGroups = userUsableGroups,
  onChange,
}: GroupRatioVisualEditorProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [detailGroup, setDetailGroup] = useState<string | null>(null)

  const registry = useMemo<RegistryEntry[]>(() => {
    const ratioMap = parseRatioMap(groupRatio)
    const usableMap = parseUsableMap(userUsableGroups)
    const topupMap = parseRatioMap(topupGroupRatio)
    const descriptionMap = parseUsableMap(groupDescriptions)
    const names = new Set([
      ...Object.keys(ratioMap),
      ...Object.keys(usableMap),
      ...Object.keys(topupMap),
      ...Object.keys(descriptionMap),
    ])
    return [...names].map((name) => ({
      name,
      ratio: normalizeRatio(ratioMap[name]),
    }))
  }, [groupRatio, userUsableGroups, topupGroupRatio, groupDescriptions])

  const registryNames = useMemo(
    () => registry.map((entry) => entry.name),
    [registry]
  )

  // Auto groups
  const autoGroupsList = useMemo(() => {
    return safeJsonParse<string[]>(autoGroups, {
      fallback: [],
      context: 'auto groups',
    })
  }, [autoGroups])

  const handleAutoGroupAdd = useCallback(
    (name: string) => {
      if (autoGroupsList.includes(name)) return
      onChange('AutoGroups', JSON.stringify([...autoGroupsList, name], null, 2))
    },
    [autoGroupsList, onChange]
  )

  const handleAutoGroupDelete = useCallback(
    (index: number) => {
      const list = autoGroupsList.filter((_, i) => i !== index)
      onChange('AutoGroups', JSON.stringify(list, null, 2))
    },
    [autoGroupsList, onChange]
  )

  const handleAutoGroupMove = useCallback(
    (index: number, direction: 'up' | 'down') => {
      const list = [...autoGroupsList]
      const newIndex = direction === 'up' ? index - 1 : index + 1
      if (newIndex < 0 || newIndex >= list.length) return
      ;[list[index], list[newIndex]] = [list[newIndex], list[index]]
      onChange('AutoGroups', JSON.stringify(list, null, 2))
    },
    [autoGroupsList, onChange]
  )

  const autoGroupCandidates = useMemo(
    () => registryNames.filter((name) => !autoGroupsList.includes(name)),
    [registryNames, autoGroupsList]
  )

  return (
    <Tabs
      value={section}
      onValueChange={(value) => onSectionChange(value as GroupSettingsSection)}
      className='min-w-0 gap-5'
    >
      <div className='min-w-0 overflow-x-auto pb-1'>
        <TabsList aria-label={t('Group settings')} className='w-full min-w-max'>
          <TabsTrigger value='pricing' className='px-3'>
            {t('Pricing groups')}
          </TabsTrigger>
          <TabsTrigger value='overrides' className='px-3'>
            {t('Special ratio rules')}
          </TabsTrigger>
          <TabsTrigger value='visibility' className='px-3'>
            {t('Special usable group rules')}
          </TabsTrigger>
          <TabsTrigger value='auto' className='px-3'>
            {t('Auto group order')}
          </TabsTrigger>
        </TabsList>
      </div>
      <TabsContent value='pricing' keepMounted className='space-y-5'>
        <GroupPricingTable
          sources={{
            groupRatio,
            userUsableGroups,
            topupGroupRatio,
            groupDescriptions,
            groupLevels,
          }}
          onChange={onChange}
          onShowDetail={setDetailGroup}
        />
        <GroupLevelPreview
          options={registryNames}
          groupRatio={groupRatio}
          userUsableGroups={userUsableGroups}
          groupDescriptions={groupDescriptions}
          groupLevels={groupLevels}
          specialGroups={groupSpecialUsableGroup}
          savedLabels={parseUsableMap(savedUserUsableGroups)}
        />
      </TabsContent>
      <TabsContent value='overrides' keepMounted>
        <GroupOverrideRules
          registry={registry}
          groupGroupRatio={groupGroupRatio}
          onChange={onChange}
        />
      </TabsContent>
      <TabsContent value='visibility' keepMounted>
        <GroupSpecialUsableRulesEditor
          value={groupSpecialUsableGroup}
          groupOptions={registryNames}
          onChange={(value) => onChange('GroupSpecialUsableGroup', value)}
        />
      </TabsContent>
      <TabsContent value='auto' keepMounted>
        <Card className={sectionCardClassName}>
          <CardHeader className={sectionHeaderClassName}>
            <CardTitle>{t('Auto group order')}</CardTitle>
            <CardDescription>
              {t(
                'Priority order for tokens in the auto group. The system tries groups from top to bottom.'
              )}
            </CardDescription>
          </CardHeader>
          <CardContent className='grid gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(16rem,0.7fr)]'>
            <div className='flex min-w-0 flex-col gap-3'>
              <GroupNameSelect
                options={autoGroupCandidates}
                value={null}
                className='w-full'
                placeholder={t('Add group')}
                onValueChange={handleAutoGroupAdd}
              />
              {autoGroupsList.length === 0 ? (
                <EmptyState
                  className='min-h-40'
                  title={t('No auto groups configured')}
                  description={t(
                    'Add groups in the order they should be tried.'
                  )}
                />
              ) : (
                <Reorder.Group
                  as='ol'
                  axis='y'
                  values={autoGroupsList}
                  onReorder={(groups) =>
                    onChange('AutoGroups', JSON.stringify(groups, null, 2))
                  }
                  aria-label={t('Auto group order')}
                  className='flex flex-col gap-2'
                >
                  {autoGroupsList.map((group, index) => (
                    <AutoGroupOrderItem
                      key={group}
                      group={group}
                      index={index}
                      count={autoGroupsList.length}
                      onMove={handleAutoGroupMove}
                      onRemove={() => handleAutoGroupDelete(index)}
                      leading={
                        <span className='text-muted-foreground w-5 shrink-0 text-center text-sm tabular-nums'>
                          {formatNumber(index + 1, locale)}
                        </span>
                      }
                    >
                      {!registryNames.includes(group) && <UnknownGroupBadge />}
                    </AutoGroupOrderItem>
                  ))}
                </Reorder.Group>
              )}
            </div>
            <div className='bg-muted/20 flex min-w-0 flex-col gap-4 self-start rounded-lg border p-4'>
              {defaultUseAutoGroupField}
              <Separator />
              {maxTokenAutoGroupsField}
            </div>
          </CardContent>
        </Card>
      </TabsContent>

      <GroupDetailSheet
        groupName={detailGroup}
        onOpenChange={(open) => {
          if (!open) setDetailGroup(null)
        }}
        registry={registry}
        topupGroupRatio={topupGroupRatio}
        userUsableGroups={userUsableGroups}
        groupDescriptions={groupDescriptions}
        groupGroupRatio={groupGroupRatio}
        autoGroups={autoGroupsList}
        groupSpecialUsableGroup={groupSpecialUsableGroup}
      />
    </Tabs>
  )
})

type GroupPricingTableProps = {
  sources: GroupPricingSources
  onChange: (field: string, value: string) => void
  onShowDetail: (name: string) => void
}

function payloadSignature(payload: GroupPricingPayload): string {
  return JSON.stringify({
    groupRatio: parseRatioMap(payload.GroupRatio),
    userUsableGroups: parseUsableMap(payload.UserUsableGroups),
    topupGroupRatio: parseRatioMap(payload.TopupGroupRatio),
    groupDescriptions: parseUsableMap(payload.GroupDescriptions),
    groupLevels: parseLevelMap(payload.GroupLevels),
  })
}

function GroupPricingTable({
  sources,
  onChange,
  onShowDetail,
}: GroupPricingTableProps) {
  const { t } = useTranslation()
  const [search, setSearch] = useState('')
  const [rows, setRows] = useState<GroupPricingRow[]>(() =>
    buildGroupPricingRows(sources)
  )
  const [levels, setLevels] = useState<Record<string, number>>(() =>
    parseLevelMap(sources.groupLevels)
  )
  const sourcesSignature = useMemo(() => pricingSignature(sources), [sources])
  // Rows and levels are the local draft. Incoming options replace them only
  // when they differ from what this table last emitted.
  const appliedSignature = useRef(sourcesSignature)

  useEffect(() => {
    if (sourcesSignature === appliedSignature.current) return
    appliedSignature.current = sourcesSignature
    setRows(buildGroupPricingRows(sources))
    setLevels(parseLevelMap(sources.groupLevels))
  }, [sources, sourcesSignature])

  const emitRows = useCallback(
    (
      nextRows: GroupPricingRow[],
      nextLevels: Record<string, number>,
      fields?: Array<keyof GroupPricingPayload>
    ) => {
      setRows(nextRows)
      setLevels(nextLevels)
      const payload = serializeGroupPricingRows(nextRows, sources, nextLevels)
      appliedSignature.current = payloadSignature(payload)
      const current: Record<keyof GroupPricingPayload, string> = {
        GroupRatio: sources.groupRatio,
        UserUsableGroups: sources.userUsableGroups,
        TopupGroupRatio: sources.topupGroupRatio,
        GroupDescriptions: sources.groupDescriptions,
        GroupLevels: sources.groupLevels,
      }
      // Editing one column saves that column only, through its own option
      // (as the JSON editor does). Writing every option on each keystroke
      // would let a description draft overwrite a stored legacy label and
      // let a label edit overwrite an independent description.
      for (const field of fields ??
        (Object.keys(payload) as Array<keyof GroupPricingPayload>)) {
        if (
          normalizeJsonString(payload[field]) ===
          normalizeJsonString(current[field])
        ) {
          continue
        }
        onChange(field, payload[field])
      }
    },
    [onChange, sources]
  )

  const updateRow = useCallback(
    (
      id: string,
      field: Exclude<keyof GroupPricingRow, '_id'>,
      value: string | boolean
    ) => {
      // Each column writes only the option(s) it changes. A rename moves the
      // row's keys in every map, so it writes all of them.
      const fieldsForField: Record<
        Exclude<keyof GroupPricingRow, '_id'>,
        Array<keyof GroupPricingPayload>
      > = {
        name: [
          'GroupRatio',
          'UserUsableGroups',
          'TopupGroupRatio',
          'GroupDescriptions',
        ],
        ratio: ['GroupRatio'],
        topupRatio: ['TopupGroupRatio'],
        selectable: ['UserUsableGroups', 'GroupDescriptions'],
        description: ['GroupDescriptions'],
      }
      const fields = fieldsForField[field]
      emitRows(
        rows.map((row) => (row._id === id ? { ...row, [field]: value } : row)),
        levels,
        fields
      )
    },
    [emitRows, rows, levels]
  )

  const moveRow = useCallback(
    (id: string, direction: -1 | 1) => {
      const from = rows.findIndex((row) => row._id === id)
      const to = from + direction
      if (from < 0 || to < 0 || to >= rows.length) return
      const next = [...rows]
      const [moved] = next.splice(from, 1)
      next.splice(to, 0, moved)
      // Moving is the only action that rewrites stored levels; every other edit
      // keeps existing ranks untouched.
      emitRows(next, reindexLevels(next, levels), ['GroupLevels'])
    },
    [emitRows, rows, levels]
  )

  const addRow = useCallback(() => {
    setSearch('')
    const existingNames = new Set(rows.map((row) => row.name))
    let index = 1
    let name = `group_${index}`
    while (existingNames.has(name)) {
      index += 1
      name = `group_${index}`
    }
    emitRows(
      [
        {
          _id: createGroupPricingId(),
          name,
          ratio: '1',
          topupRatio: '',
          selectable: true,
          description: '',
        },
        ...rows,
      ],
      levels,
      ['GroupRatio', 'UserUsableGroups', 'TopupGroupRatio']
    )
  }, [emitRows, rows, levels])

  const removeRow = useCallback(
    (id: string) => {
      emitRows(
        rows.filter((row) => row._id !== id),
        levels,
        [
          'GroupRatio',
          'UserUsableGroups',
          'TopupGroupRatio',
          'GroupDescriptions',
        ]
      )
    },
    [emitRows, rows, levels]
  )

  const duplicateNames = useMemo(() => {
    const counts = new Map<string, number>()
    for (const row of rows) {
      const name = row.name.trim()
      if (!name) continue
      counts.set(name, (counts.get(name) ?? 0) + 1)
    }
    return [...counts.entries()]
      .filter(([, count]) => count > 1)
      .map(([name]) => name)
  }, [rows])

  // Levels are shown as positions so legacy ranks stay stable until a move.
  const levelByRowId = useMemo(() => {
    const map = new Map<string, number>()
    let position = 0
    for (const row of rows) {
      if (row.name.trim() === 'auto') continue
      position += 1
      map.set(row._id, position)
    }
    return map
  }, [rows])

  const query = search.trim().toLowerCase()
  const visibleRows = rows.filter(
    (row) =>
      !query ||
      row.name.toLowerCase().includes(query) ||
      row.description.toLowerCase().includes(query)
  )

  const moveDisabled = (row: GroupPricingRow, direction: -1 | 1) => {
    if (query) return true
    if (row.name.trim() === 'auto') return true
    const index = rows.findIndex((item) => item._id === row._id)
    const neighbor = rows[index + direction]
    return !neighbor || neighbor.name.trim() === 'auto'
  }

  return (
    <Card className={sectionCardClassName}>
      <CardHeader className={sectionHeaderClassName}>
        <div className='flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between'>
          <div>
            <CardTitle>{t('Pricing groups')}</CardTitle>
            <CardDescription>
              {t(
                'All group names live here. Ratio applies when calls are billed as this group; top-up ratio applies to users whose account is in this group.'
              )}
            </CardDescription>
          </div>
          <Button onClick={addRow} size='sm' className='sm:self-start'>
            <Plus className='mr-2 h-4 w-4' />
            {t('Add group')}
          </Button>
        </div>
      </CardHeader>
      <CardContent>
        <div className='flex min-w-0 flex-col gap-4'>
          <p className='text-muted-foreground text-sm'>
            {t(
              'Rows are sorted by level, from lowest to highest. Moving a row numbers the listed groups 1, 2, 3 in the new order; groups without a level are never inherited.'
            )}
          </p>
          <InputGroup className='max-w-sm'>
            <InputGroupAddon>
              <Search aria-hidden='true' />
            </InputGroupAddon>
            <InputGroupInput
              value={search}
              onChange={(event) => setSearch(event.target.value)}
              aria-label={t('Search groups by name or description')}
              placeholder={t('Search groups by name or description')}
            />
            {search && (
              <InputGroupAddon align='inline-end'>
                <InputGroupButton
                  size='icon-xs'
                  aria-label={t('Clear search')}
                  onClick={() => setSearch('')}
                >
                  <X aria-hidden='true' />
                </InputGroupButton>
              </InputGroupAddon>
            )}
          </InputGroup>
          <StaticDataTable
            tableClassName='min-w-[860px]'
            tableProps={{ 'aria-label': t('Pricing groups') }}
            data={visibleRows}
            getRowKey={(row) => row._id}
            emptyClassName='text-muted-foreground h-20 text-sm'
            emptyContent={
              <EmptyState
                className='min-h-40'
                title={
                  query
                    ? t('No results found')
                    : t('No groups yet. Add a group to get started.')
                }
                action={
                  query ? (
                    <Button
                      variant='outline'
                      size='sm'
                      onClick={() => setSearch('')}
                    >
                      {t('Clear search')}
                    </Button>
                  ) : undefined
                }
              />
            }
            columns={[
              {
                id: 'level',
                header: t('Level'),
                className: 'w-16',
                cell: (row) => (
                  <span className='text-muted-foreground text-sm tabular-nums'>
                    {levelByRowId.get(row._id) ?? '-'}
                  </span>
                ),
              },
              {
                id: 'group',
                header: t('Group name'),
                className: 'min-w-40',
                cell: (row) => (
                  <Input
                    value={row.name}
                    aria-label={t('Group name')}
                    onChange={(event) =>
                      updateRow(row._id, 'name', event.target.value)
                    }
                    aria-invalid={duplicateNames.includes(row.name.trim())}
                  />
                ),
              },
              {
                id: 'ratio',
                header: t('Ratio'),
                className: 'w-28',
                cell: (row) => (
                  <Input
                    type='number'
                    min={0}
                    step={0.0001}
                    value={row.ratio}
                    aria-label={t('Ratio')}
                    onChange={(event) =>
                      updateRow(row._id, 'ratio', event.target.value)
                    }
                  />
                ),
              },
              {
                id: 'topup-ratio',
                header: t('Top-up ratio'),
                className: 'w-28',
                cell: (row) => (
                  <Input
                    type='number'
                    min={0}
                    step={0.0001}
                    value={row.topupRatio}
                    aria-label={t('Top-up ratio')}
                    placeholder={t('Not set')}
                    onChange={(event) =>
                      updateRow(row._id, 'topupRatio', event.target.value)
                    }
                  />
                ),
              },
              {
                id: 'selectable',
                header: t('Global default visible'),
                className: 'w-32 text-center',
                cell: (row) => (
                  <div className='flex justify-center'>
                    <Checkbox
                      checked={row.selectable}
                      onCheckedChange={(checked) =>
                        updateRow(row._id, 'selectable', checked === true)
                      }
                      aria-label={t('Global default visible')}
                    />
                  </div>
                ),
              },
              {
                id: 'description',
                header: t('Description'),
                className: 'min-w-56',
                cell: (row) => (
                  <Input
                    value={row.description}
                    aria-label={t('Group description')}
                    placeholder={t('Group description')}
                    onChange={(event) =>
                      updateRow(row._id, 'description', event.target.value)
                    }
                  />
                ),
              },
              {
                id: 'actions',
                header: t('Actions'),
                className: 'text-right',
                cellClassName: 'text-right',
                cell: (row) => (
                  <div className='flex justify-end gap-1'>
                    <Button
                      variant='ghost'
                      size='sm'
                      className='size-7 p-0'
                      aria-label={t('Move {{group}} up', {
                        group: row.name.trim(),
                      })}
                      disabled={moveDisabled(row, -1)}
                      onClick={() => moveRow(row._id, -1)}
                    >
                      <ChevronUp className='h-4 w-4' />
                    </Button>
                    <Button
                      variant='ghost'
                      size='sm'
                      className='size-7 p-0'
                      aria-label={t('Move {{group}} down', {
                        group: row.name.trim(),
                      })}
                      disabled={moveDisabled(row, 1)}
                      onClick={() => moveRow(row._id, 1)}
                    >
                      <ChevronDown className='h-4 w-4' />
                    </Button>
                    <Button
                      variant='ghost'
                      size='sm'
                      className='size-7 p-0'
                      onClick={() => onShowDetail(row.name.trim())}
                      disabled={!row.name.trim()}
                      aria-label={t('Details')}
                    >
                      <Info className='h-4 w-4' />
                    </Button>
                    <Button
                      variant='ghost'
                      size='sm'
                      className='size-7 p-0'
                      onClick={() => removeRow(row._id)}
                      aria-label={t('Delete')}
                    >
                      <Trash2 className='h-4 w-4' />
                    </Button>
                  </div>
                ),
              },
            ]}
          />

          {duplicateNames.length > 0 && (
            <p className='text-destructive text-sm'>
              {t('Duplicate group names: {{names}}', {
                names: duplicateNames.join(', '),
              })}
            </p>
          )}
        </div>
      </CardContent>
    </Card>
  )
}

type GroupLevelPreviewProps = {
  options: string[]
  groupRatio: string
  userUsableGroups: string
  groupDescriptions: string
  groupLevels: string
  specialGroups: string
  savedLabels?: Record<string, string>
}

function describeSpecialRules(
  rules: unknown,
  userGroup: string
): Map<string, string> {
  const labels = new Map<string, string>()
  if (!rules || typeof rules !== 'object' || Array.isArray(rules)) {
    return labels
  }
  const userRules = (rules as Record<string, unknown>)[userGroup]
  if (!userRules || typeof userRules !== 'object' || Array.isArray(userRules)) {
    return labels
  }
  for (const [rule, label] of Object.entries(userRules)) {
    if (rule.startsWith('-:')) continue
    const group = rule.startsWith('+:') ? rule.slice(2) : rule
    if (group && typeof label === 'string' && label.trim()) {
      labels.set(group, label)
    }
  }
  return labels
}

// The preview resolves the same draft the save flow submits, without persisting
// it. The draft ratios, levels and grants are sent as the draft edit so the
// server's visibility filter and inherited labels both follow the draft. The
// server's response is authoritative: visible groups and their resolved labels
// (legacy manual label, rule label of the selected user group, explicit
// description) are used as-is, with a local fallback only for older responses
// or groups the resolver did not label.
function GroupLevelPreview({
  options,
  groupRatio,
  userUsableGroups,
  groupDescriptions,
  groupLevels,
  specialGroups,
  savedLabels = {},
}: GroupLevelPreviewProps) {
  const { t } = useTranslation()
  const [previewGroup, setPreviewGroup] = useState<string | null>(null)
  // Legacy level settings can rank groups that have no ratio row yet. They
  // are not table rows, but they must stay selectable so their inherited
  // result can be checked.
  const previewOptions = useMemo(
    () => [
      ...new Set([...options, ...Object.keys(parseLevelMap(groupLevels))]),
    ],
    [options, groupLevels]
  )
  const draft = useMemo(() => {
    const ratioMap = parseRatioMap(groupRatio)
    const specialMap = safeJsonParse<Record<string, unknown>>(specialGroups, {
      fallback: {},
      silent: true,
    })
    return {
      user_group: previewGroup ?? '',
      levels: parseLevelMap(groupLevels),
      usable_groups: parseUsableMap(userUsableGroups),
      descriptions: parseUsableMap(groupDescriptions),
      special_groups: specialMap,
      // The ratio draft is sent as-is so the server can evaluate the same
      // filter and rank inheritance it applies to the saved options.
      group_ratio: ratioMap,
    }
  }, [
    previewGroup,
    groupRatio,
    userUsableGroups,
    groupDescriptions,
    groupLevels,
    specialGroups,
  ])
  const preview = useMutation({
    mutationFn: async (request: typeof draft) => {
      const response = await api.post<{
        success: boolean
        message?: string
        data: { groups?: string[]; descriptions?: Record<string, string> }
      }>('/api/group/preview', request as unknown as Record<string, unknown>)
      const data = requireServerSuccess(response.data).data
      return {
        groups: data?.groups ?? [],
        descriptions: data?.descriptions ?? {},
      }
    },
  })
  const previewLabels = new Map<string, string>()
  // Label order matches ResolveUserUsableGroups: legacy manual grant, rule
  // grant of the selected user group, then the explicit description. A cleared
  // description is an explicit empty entry, so it falls back to the label
  // supplied by the grant rather than resurrecting the saved description.
  for (const [group, label] of Object.entries(draft.usable_groups)) {
    if (label.trim()) previewLabels.set(group, label.trim())
  }
  // Labels the draft omits keep their saved values, as they would after save.
  for (const [group, label] of Object.entries(savedLabels)) {
    if (!previewLabels.has(group) && label.trim()) {
      previewLabels.set(group, label.trim())
    }
  }
  const ruleLabels = describeSpecialRules(
    draft.special_groups,
    draft.user_group
  )
  for (const [group, label] of ruleLabels) {
    previewLabels.set(group, label.trim())
  }
  // The server returns the resolved label map, so draft and saved state are
  // already consistent there; the local maps only fill groups outside it.
  const previewText = (preview.data?.groups ?? [])
    .map(
      (group) =>
        preview.data?.descriptions?.[group] || previewLabels.get(group) || group
    )
    .join(', ')
  // A result stays visible only while the draft it was computed from is intact.
  const previewCurrent = useMemo(() => {
    const variables = preview.variables
    if (variables === undefined) return false
    return JSON.stringify(variables) === JSON.stringify(draft)
  }, [preview.variables, draft])

  return (
    <Card className={sectionCardClassName}>
      <CardHeader className={sectionHeaderClassName}>
        <CardTitle>{t('Preview visible groups')}</CardTitle>
        <CardDescription>
          {t(
            'Check which groups a user group can select with the levels and descriptions in this draft.'
          )}
        </CardDescription>
      </CardHeader>
      <CardContent className='flex flex-wrap items-center gap-2'>
        <Combobox
          aria-label={t('Select user group to preview')}
          options={previewOptions.map((group) => ({
            value: group,
            label: group,
          }))}
          value={previewGroup}
          onValueChange={(value) => {
            setPreviewGroup(value)
            preview.reset()
          }}
          placeholder={t('Select user group to preview')}
        />
        <Button
          variant='outline'
          disabled={!previewGroup || preview.isPending}
          onClick={() => {
            if (previewGroup) preview.mutate(draft)
          }}
        >
          {t('Preview visible groups')}
        </Button>
        {previewCurrent && preview.isError && (
          <p role='alert' className='text-destructive text-sm'>
            {t('Failed to load groups')}
          </p>
        )}
        {previewCurrent && preview.isSuccess && (
          <p role='status' className='text-sm break-words'>
            {previewText || t('No groups available')}
          </p>
        )}
      </CardContent>
    </Card>
  )
}

type GroupOverride = {
  targetGroup: string
  ratio: number
}

type GroupOverrideRulesProps = {
  registry: RegistryEntry[]
  groupGroupRatio: string
  onChange: (field: string, value: string) => void
}

function GroupOverrideRules({
  registry,
  groupGroupRatio,
  onChange,
}: GroupOverrideRulesProps) {
  const { t } = useTranslation()
  const [userGroupDialogOpen, setUserGroupDialogOpen] = useState(false)
  const [userGroupInput, setUserGroupInput] = useState<string | null>(null)
  const [overrideDialogOpen, setOverrideDialogOpen] = useState(false)
  const [overrideUserGroup, setOverrideUserGroup] = useState<string | null>(
    null
  )
  const [overrideEditData, setOverrideEditData] =
    useState<GroupOverride | null>(null)

  const registryNames = useMemo(
    () => registry.map((entry) => entry.name),
    [registry]
  )

  const baseRatioByName = useMemo(() => {
    const map = new Map<string, number>()
    for (const entry of registry) map.set(entry.name, entry.ratio)
    return map
  }, [registry])

  const groupGroupRatioList = useMemo(() => {
    const map = parseNestedRatioMap(groupGroupRatio)
    return Object.entries(map).map(([userGroup, overrides]) => ({
      userGroup,
      overrides: Object.entries(overrides).map(([targetGroup, ratio]) => ({
        targetGroup,
        ratio,
      })),
    }))
  }, [groupGroupRatio])

  const emitMap = useCallback(
    (map: Record<string, Record<string, number>>) => {
      onChange('GroupGroupRatio', JSON.stringify(map, null, 2))
    },
    [onChange]
  )

  const handleUserGroupSave = useCallback(() => {
    if (!userGroupInput) return
    const map = parseNestedRatioMap(groupGroupRatio)
    if (!map[userGroupInput]) {
      map[userGroupInput] = {}
    }
    emitMap(map)
    setUserGroupDialogOpen(false)
    setUserGroupInput(null)
  }, [userGroupInput, groupGroupRatio, emitMap])

  const handleUserGroupDelete = useCallback(
    (userGroup: string) => {
      const map = parseNestedRatioMap(groupGroupRatio)
      delete map[userGroup]
      emitMap(map)
    },
    [groupGroupRatio, emitMap]
  )

  const handleOverrideAdd = useCallback((userGroup: string) => {
    setOverrideUserGroup(userGroup)
    setOverrideEditData(null)
    setOverrideDialogOpen(true)
  }, [])

  const handleOverrideEdit = useCallback(
    (userGroup: string, override: GroupOverride) => {
      setOverrideUserGroup(userGroup)
      setOverrideEditData(override)
      setOverrideDialogOpen(true)
    },
    []
  )

  const handleOverrideSave = useCallback(
    (targetGroup: string, ratio: number, oldTargetGroup?: string) => {
      if (!overrideUserGroup) return
      const map = parseNestedRatioMap(groupGroupRatio)
      if (!map[overrideUserGroup]) {
        map[overrideUserGroup] = {}
      }
      if (oldTargetGroup && oldTargetGroup !== targetGroup) {
        delete map[overrideUserGroup][oldTargetGroup]
      }
      map[overrideUserGroup][targetGroup] = ratio
      emitMap(map)
      setOverrideDialogOpen(false)
    },
    [overrideUserGroup, groupGroupRatio, emitMap]
  )

  const handleOverrideDelete = useCallback(
    (userGroup: string, targetGroup: string) => {
      const map = parseNestedRatioMap(groupGroupRatio)
      if (map[userGroup]) {
        delete map[userGroup][targetGroup]
        if (Object.keys(map[userGroup]).length === 0) {
          delete map[userGroup]
        }
      }
      emitMap(map)
    },
    [groupGroupRatio, emitMap]
  )

  return (
    <Card className={sectionCardClassName}>
      <CardHeader className={sectionHeaderClassName}>
        <CardTitle>{t('Special ratio rules')}</CardTitle>
        <CardDescription>
          {t(
            'Each rule reads as a sentence: users of one group pay a special ratio when billed as another group. Without a rule, the billing group base ratio applies.'
          )}
        </CardDescription>
      </CardHeader>
      <CardContent>
        <div className='space-y-4'>
          <Button
            onClick={() => {
              setUserGroupInput(null)
              setUserGroupDialogOpen(true)
            }}
            size='sm'
          >
            <Plus className='mr-2 h-4 w-4' />
            {t('Add user group')}
          </Button>
          {groupGroupRatioList.length === 0 && (
            <EmptyState
              className='min-h-40'
              title={t('No special ratios configured')}
              description={t(
                'Base group ratios apply until you add an override.'
              )}
            />
          )}
          {groupGroupRatioList.length > 0 && (
            <div className='space-y-3'>
              {groupGroupRatioList.map((userGroupData) => (
                <Collapsible key={userGroupData.userGroup}>
                  <div className='rounded-lg border'>
                    <div className='flex items-center justify-between gap-2 p-3'>
                      <CollapsibleTrigger
                        render={
                          <Button
                            variant='ghost'
                            className='h-auto min-w-0 justify-start whitespace-normal'
                          />
                        }
                        aria-label={t('Rules for {{group}}', {
                          group: userGroupData.userGroup,
                        })}
                      >
                        <ChevronDown
                          className='size-4 shrink-0'
                          aria-hidden='true'
                        />
                        <span className='min-w-0 truncate font-semibold'>
                          {userGroupData.userGroup}
                        </span>
                        {!registryNames.includes(userGroupData.userGroup) && (
                          <AlertTriangle
                            className='text-destructive h-4 w-4'
                            aria-label={t('Not in pricing table')}
                          />
                        )}
                        <span className='text-muted-foreground text-sm'>
                          {t('{{count}} override', {
                            count: userGroupData.overrides.length,
                          })}
                        </span>
                      </CollapsibleTrigger>
                      <div className='flex shrink-0 gap-1'>
                        <Button
                          variant='ghost'
                          size='sm'
                          aria-label={t('Add ratio override')}
                          onClick={() =>
                            handleOverrideAdd(userGroupData.userGroup)
                          }
                        >
                          <Plus className='h-4 w-4' />
                        </Button>
                        <Button
                          variant='ghost'
                          size='sm'
                          aria-label={t('Remove {{group}}', {
                            group: userGroupData.userGroup,
                          })}
                          onClick={() =>
                            handleUserGroupDelete(userGroupData.userGroup)
                          }
                        >
                          <Trash2 className='h-4 w-4' />
                        </Button>
                      </div>
                    </div>
                    <CollapsibleContent>
                      {userGroupData.overrides.length > 0 && (
                        <div className='border-t'>
                          <StaticDataTable
                            className='rounded-none border-0'
                            data={userGroupData.overrides}
                            getRowKey={(override) => override.targetGroup}
                            columns={[
                              {
                                id: 'target-group',
                                header: t('Billing group'),
                                cellClassName: 'font-medium',
                                cell: (override) => (
                                  <span className='inline-flex max-w-48 items-center gap-1.5'>
                                    <span
                                      className='truncate'
                                      title={override.targetGroup}
                                    >
                                      {override.targetGroup}
                                    </span>
                                    {!registryNames.includes(
                                      override.targetGroup
                                    ) && (
                                      <AlertTriangle
                                        className='text-destructive h-3.5 w-3.5'
                                        aria-label={t('Not in pricing table')}
                                      />
                                    )}
                                  </span>
                                ),
                              },
                              {
                                id: 'ratio',
                                header: t('Ratio'),
                                cell: (override) => {
                                  const baseRatio = baseRatioByName.get(
                                    override.targetGroup
                                  )
                                  return (
                                    <span className='inline-flex items-center gap-1.5'>
                                      {override.ratio}
                                      {baseRatio !== undefined &&
                                        baseRatio !== override.ratio && (
                                          <span className='text-muted-foreground text-xs'>
                                            {t('(instead of {{ratio}})', {
                                              ratio: baseRatio,
                                            })}
                                          </span>
                                        )}
                                    </span>
                                  )
                                },
                              },
                              {
                                id: 'actions',
                                header: t('Actions'),
                                className: 'text-right',
                                cellClassName: 'text-right',
                                cell: (override) => (
                                  <StaticRowActions
                                    editLabel={t('Edit')}
                                    deleteLabel={t('Delete')}
                                    menuLabel={t('Open menu')}
                                    onEdit={() =>
                                      handleOverrideEdit(
                                        userGroupData.userGroup,
                                        override
                                      )
                                    }
                                    onDelete={() =>
                                      handleOverrideDelete(
                                        userGroupData.userGroup,
                                        override.targetGroup
                                      )
                                    }
                                  />
                                ),
                              },
                            ]}
                          />
                        </div>
                      )}
                    </CollapsibleContent>
                  </div>
                </Collapsible>
              ))}
            </div>
          )}
        </div>
      </CardContent>

      {/* Add user group dialog */}
      <Dialog
        open={userGroupDialogOpen}
        onOpenChange={setUserGroupDialogOpen}
        title={t('Add user group')}
        description={t(
          'Create a new user group to configure ratio overrides for.'
        )}
        contentHeight='auto'
        bodyClassName='space-y-4'
        footer={
          <>
            <Button
              variant='outline'
              onClick={() => setUserGroupDialogOpen(false)}
            >
              {t('Cancel')}
            </Button>
            <Button onClick={handleUserGroupSave} disabled={!userGroupInput}>
              {t('Add')}
            </Button>
          </>
        }
      >
        <div className='space-y-4 py-4'>
          <div className='space-y-2'>
            <Label>{t('User group name')}</Label>
            <GroupNameSelect
              className='w-full'
              options={registryNames}
              value={userGroupInput}
              placeholder={t('Select a group')}
              onValueChange={setUserGroupInput}
            />
          </div>
        </div>
      </Dialog>

      <GroupOverrideDialog
        open={overrideDialogOpen}
        onOpenChange={setOverrideDialogOpen}
        onSave={handleOverrideSave}
        editData={overrideEditData}
        userGroup={overrideUserGroup}
        groupOptions={registryNames}
        baseRatioByName={baseRatioByName}
      />
    </Card>
  )
}

type GroupOverrideDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  onSave: (targetGroup: string, ratio: number, oldTargetGroup?: string) => void
  editData: GroupOverride | null
  userGroup: string | null
  groupOptions: string[]
  baseRatioByName: Map<string, number>
}

function GroupOverrideDialog({
  open,
  onOpenChange,
  onSave,
  editData,
  userGroup,
  groupOptions,
  baseRatioByName,
}: GroupOverrideDialogProps) {
  const { t } = useTranslation()
  const [targetGroup, setTargetGroup] = useState<string | null>(null)
  const [ratio, setRatio] = useState('')

  useEffect(() => {
    if (!open) {
      setTargetGroup(null)
      setRatio('')
      return
    }

    setTargetGroup(editData?.targetGroup ?? null)
    setRatio(editData ? String(editData.ratio) : '')
  }, [editData, open])

  const baseRatio = targetGroup ? baseRatioByName.get(targetGroup) : undefined

  const handleSave = () => {
    if (!targetGroup || !ratio.trim()) return
    const parsedRatio = Number.parseFloat(ratio)
    if (Number.isNaN(parsedRatio)) return

    onSave(targetGroup, parsedRatio, editData?.targetGroup)
    setTargetGroup(null)
    setRatio('')
  }

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={editData ? t('Edit ratio override') : t('Add ratio override')}
      description={
        userGroup
          ? t(
              'Configure a custom ratio for "{{userGroup}}" users when using a specific token group.',
              { userGroup }
            )
          : t(
              'Configure a custom ratio for when users use a specific token group.'
            )
      }
      contentHeight='auto'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button variant='outline' onClick={() => onOpenChange(false)}>
            {t('Cancel')}
          </Button>
          <Button onClick={handleSave}>
            {editData ? t('Update') : t('Add')}
          </Button>
        </>
      }
    >
      <div className='space-y-4 py-4'>
        <div className='space-y-2'>
          <Label>{t('Billing group')}</Label>
          <GroupNameSelect
            className='w-full'
            options={groupOptions}
            value={targetGroup}
            placeholder={t('Select a group')}
            onValueChange={setTargetGroup}
          />
          <p className='text-muted-foreground text-xs'>
            {t('The token group that will have a custom ratio')}
          </p>
        </div>
        <div className='space-y-2'>
          <Label>{t('Ratio')}</Label>
          <Input
            value={ratio}
            onChange={(e) => {
              const val = e.target.value
              if (val === '' || !Number.isNaN(Number.parseFloat(val))) {
                setRatio(val)
              }
            }}
            placeholder={baseRatio === undefined ? '0.9' : String(baseRatio)}
          />
          <p className='text-muted-foreground text-xs'>
            {baseRatio !== undefined
              ? t('(instead of {{ratio}})', { ratio: baseRatio })
              : t(
                  'Multiplier applied when {{userGroup}} uses {{targetGroup}}',
                  {
                    userGroup: userGroup || t('this user group'),
                    targetGroup: targetGroup || t('this token group'),
                  }
                )}
          </p>
        </div>
      </div>
    </Dialog>
  )
}

type GroupDetailSheetProps = {
  groupName: string | null
  onOpenChange: (open: boolean) => void
  registry: RegistryEntry[]
  topupGroupRatio: string
  userUsableGroups: string
  groupDescriptions: string
  groupGroupRatio: string
  autoGroups: string[]
  groupSpecialUsableGroup: string
}

type VisibilityRule = {
  userGroup: string
  visible: boolean
  description: string
}

function parseSpecialGroupKey(rawKey: string): {
  visible: boolean
  groupName: string
} {
  if (rawKey.startsWith('-:')) {
    return { visible: false, groupName: rawKey.slice(2) }
  }
  if (rawKey.startsWith('+:')) {
    return { visible: true, groupName: rawKey.slice(2) }
  }
  return { visible: true, groupName: rawKey }
}

function GroupDetailSheet(props: GroupDetailSheetProps) {
  const { t } = useTranslation()
  const name = props.groupName

  const detail = useMemo(() => {
    if (!name) return null

    const entry = props.registry.find((item) => item.name === name)
    const topupMap = parseRatioMap(props.topupGroupRatio)
    const usableMap = parseUsableMap(props.userUsableGroups)
    const descriptionMap = parseUsableMap(props.groupDescriptions)
    const overrideMap = parseNestedRatioMap(props.groupGroupRatio)
    const specialMap = safeJsonParse<Record<string, Record<string, string>>>(
      props.groupSpecialUsableGroup,
      { fallback: {}, silent: true }
    )

    // Overrides that apply when other user groups bill as this group
    const incomingOverrides: { userGroup: string; ratio: number }[] = []
    for (const [userGroup, overrides] of Object.entries(overrideMap)) {
      if (Object.hasOwn(overrides, name)) {
        incomingOverrides.push({ userGroup, ratio: overrides[name] })
      }
    }

    // Overrides that apply when users of this group bill as other groups
    const outgoingOverrides = Object.entries(overrideMap[name] ?? {}).map(
      ([targetGroup, ratio]) => ({ targetGroup, ratio })
    )

    // Visibility rules targeting this group
    const visibilityRules: VisibilityRule[] = []
    for (const [userGroup, inner] of Object.entries(specialMap)) {
      if (typeof inner !== 'object' || inner === null) continue
      for (const [rawKey, desc] of Object.entries(inner)) {
        const parsed = parseSpecialGroupKey(rawKey)
        if (parsed.groupName !== name) continue
        visibilityRules.push({
          userGroup,
          visible: parsed.visible,
          description: typeof desc === 'string' ? desc : '',
        })
      }
    }

    const autoIndex = props.autoGroups.indexOf(name)

    return {
      ratio: entry?.ratio,
      topupRatio: Object.hasOwn(topupMap, name) ? String(topupMap[name]) : null,
      selectable: Object.hasOwn(usableMap, name),
      description: String(descriptionMap[name] ?? usableMap[name] ?? ''),
      incomingOverrides,
      outgoingOverrides,
      visibilityRules,
      autoIndex,
    }
  }, [
    name,
    props.registry,
    props.topupGroupRatio,
    props.userUsableGroups,
    props.groupDescriptions,
    props.groupGroupRatio,
    props.autoGroups,
    props.groupSpecialUsableGroup,
  ])

  return (
    <Sheet open={name !== null} onOpenChange={props.onOpenChange}>
      <SheetContent
        side='right'
        className={sideDrawerContentClassName('sm:max-w-lg')}
      >
        <SheetHeader className={sideDrawerHeaderClassName()}>
          <SheetTitle>
            {t('Group details')}
            {name ? `: ${name}` : ''}
          </SheetTitle>
          <SheetDescription>
            {t('Everything configured for this group, in one place.')}
          </SheetDescription>
        </SheetHeader>

        {detail && (
          <div className={sideDrawerFormClassName('gap-5')}>
            <section className='space-y-2'>
              <h3 className='text-sm font-semibold'>{t('Overview')}</h3>
              <dl className='space-y-1.5 text-sm'>
                <div className='flex justify-between'>
                  <dt className='text-muted-foreground'>{t('Ratio')}</dt>
                  <dd className='font-medium'>{detail.ratio ?? '-'}</dd>
                </div>
                <div className='flex justify-between'>
                  <dt className='text-muted-foreground'>{t('Top-up ratio')}</dt>
                  <dd className='font-medium'>
                    {detail.topupRatio ?? t('Not set')}
                  </dd>
                </div>
                <div className='flex justify-between'>
                  <dt className='text-muted-foreground'>
                    {t('Global default visible')}
                  </dt>
                  <dd className='font-medium'>
                    {detail.selectable ? t('Yes') : t('No')}
                  </dd>
                </div>
                {detail.description && (
                  <div className='flex justify-between gap-4'>
                    <dt className='text-muted-foreground'>
                      {t('Description')}
                    </dt>
                    <dd className='text-right font-medium'>
                      {detail.description}
                    </dd>
                  </div>
                )}
                <div className='flex justify-between'>
                  <dt className='text-muted-foreground'>
                    {t('Auto group order')}
                  </dt>
                  <dd className='font-medium'>
                    {detail.autoIndex >= 0
                      ? t('Position {{position}}', {
                          position: detail.autoIndex + 1,
                        })
                      : t('Not included')}
                  </dd>
                </div>
              </dl>
            </section>

            <section className='space-y-2'>
              <h3 className='text-sm font-semibold'>
                {t('Ratio overrides when billed as this group')}
              </h3>
              {detail.incomingOverrides.length === 0 ? (
                <p className='text-muted-foreground text-sm'>{t('None')}</p>
              ) : (
                <ul className='space-y-1 text-sm'>
                  {detail.incomingOverrides.map((item) => (
                    <li
                      key={item.userGroup}
                      className='flex justify-between rounded-md border px-3 py-1.5'
                    >
                      <span>
                        {t('Users in {{group}}', { group: item.userGroup })}
                      </span>
                      <span className='font-medium'>{item.ratio}</span>
                    </li>
                  ))}
                </ul>
              )}
            </section>

            <section className='space-y-2'>
              <h3 className='text-sm font-semibold'>
                {t('Ratio overrides for users of this group')}
              </h3>
              {detail.outgoingOverrides.length === 0 ? (
                <p className='text-muted-foreground text-sm'>{t('None')}</p>
              ) : (
                <ul className='space-y-1 text-sm'>
                  {detail.outgoingOverrides.map((item) => (
                    <li
                      key={item.targetGroup}
                      className='flex justify-between rounded-md border px-3 py-1.5'
                    >
                      <span>
                        {t('When billed as {{group}}', {
                          group: item.targetGroup,
                        })}
                      </span>
                      <span className='font-medium'>{item.ratio}</span>
                    </li>
                  ))}
                </ul>
              )}
            </section>

            <section className='space-y-2'>
              <h3 className='text-sm font-semibold'>
                {t('Special visibility rules')}
              </h3>
              {detail.visibilityRules.length === 0 ? (
                <p className='text-muted-foreground text-sm'>{t('None')}</p>
              ) : (
                <ul className='space-y-1 text-sm'>
                  {detail.visibilityRules.map((rule) => (
                    <li
                      key={`${rule.userGroup}-${rule.visible}`}
                      className='flex items-center justify-between rounded-md border px-3 py-1.5'
                    >
                      <span>
                        {rule.visible
                          ? t('Extra visible to {{group}}', {
                              group: rule.userGroup,
                            })
                          : t('Hidden from {{group}}', {
                              group: rule.userGroup,
                            })}
                      </span>
                      <StatusBadge
                        variant={rule.visible ? 'info' : 'danger'}
                        copyable={false}
                      >
                        {rule.visible ? t('Visible') : t('Hidden')}
                      </StatusBadge>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          </div>
        )}
      </SheetContent>
    </Sheet>
  )
}
