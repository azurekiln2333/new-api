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
import { zodResolver } from '@hookform/resolvers/zod'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { beforeEach, afterEach, describe, expect, it, vi } from 'vitest'
import { z } from 'zod'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { SettingsPageProvider } from '../../components/settings-page-context'
import { positiveIntegerSchema } from '../../utils/numeric-field'
import { GroupRatioForm } from '../group-ratio-form'
import { GroupSpecialUsableRulesEditor } from '../group-special-usable-editor'
import { RatioSettingsCard } from '../ratio-settings-card'

const originalAuth = useAuthStore.getState().auth

beforeEach(() => {
  useAuthStore.setState({ auth: { ...originalAuth, user: null } })
  vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: [{ key: 'GroupLevels', value: '{"default":0,"vip":1}' }],
    },
  })
})
afterEach(() => {
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

const defaults = {
  GroupRatio: '{"default":1,"vip":0.8}',
  TopupGroupRatio: '{"vip":1.2}',
  UserUsableGroups: '{"default":"Standard access","vip":"Premium access"}',
  GroupDescriptions: '{}',
  GroupLevels: '{"default":0,"vip":1}',
  GroupGroupRatio: '{}',
  AutoGroups: '["default","vip"]',
  MaxTokenAutoGroups: 5,
  DefaultUseAutoGroup: false,
  GroupSpecialUsableGroup: '{}',
}

const modelDefaults = {
  ModelPrice: '{}',
  ModelRatio: '{}',
  CacheRatio: '{}',
  CreateCacheRatio: '{}',
  CompletionRatio: '{}',
  ImageRatio: '{}',
  AudioRatio: '{}',
  AudioCompletionRatio: '{}',
  ExposeRatioEnabled: false,
  BillingMode: '{}',
  BillingExpr: '{}',
  PluginBillingExpr: '{}',
}

const schema = z.object({
  GroupRatio: z.string(),
  TopupGroupRatio: z.string(),
  UserUsableGroups: z.string(),
  GroupDescriptions: z.string(),
  GroupLevels: z.string(),
  GroupGroupRatio: z.string(),
  AutoGroups: z.string(),
  MaxTokenAutoGroups: positiveIntegerSchema('Enter a positive integer'),
  DefaultUseAutoGroup: z.boolean(),
  GroupSpecialUsableGroup: z.string(),
})

function Fixture(props: {
  onSave?: (values: typeof defaults) => Promise<void>
  initial?: Partial<typeof defaults>
  isSaving?: boolean
}) {
  const [client] = useState(
    () =>
      new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      })
  )
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  const form = useForm({
    defaultValues: { ...defaults, ...props.initial },
    resolver: zodResolver(schema),
  })
  return (
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <div ref={setActions} />
        <GroupRatioForm
          form={form}
          onSave={props.onSave ?? (async () => {})}
          isSaving={props.isSaving ?? false}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
}

function RatioCardFixture({
  groupDefaults,
}: {
  groupDefaults: typeof defaults
}) {
  const [client] = useState(
    () =>
      new QueryClient({
        defaultOptions: {
          queries: { retry: false },
          mutations: { retry: false },
        },
      })
  )
  const [actions, setActions] = useState<HTMLDivElement | null>(null)
  return (
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <div ref={setActions} />
        <RatioSettingsCard
          modelDefaults={modelDefaults}
          groupDefaults={groupDefaults}
          toolPricesDefault='{}'
          visibleTabs={['groups']}
        />
      </SettingsPageProvider>
    </QueryClientProvider>
  )
}

describe('group settings workspace', () => {
  it('filters by description and clears search without discarding edits', async () => {
    const user = userEvent.setup()
    render(<Fixture />)
    const search = screen.getByRole('textbox', {
      name: 'Search groups by name or description',
    })
    await user.type(search, 'PREMIUM')
    expect(screen.getAllByRole('textbox', { name: 'Group name' })).toHaveLength(
      1
    )
    expect(screen.getByRole('textbox', { name: 'Group name' })).toHaveValue(
      'vip'
    )
    await user.clear(screen.getByRole('spinbutton', { name: 'Ratio' }))
    await user.type(screen.getByRole('spinbutton', { name: 'Ratio' }), '0.6')
    await user.click(screen.getByRole('button', { name: 'Clear search' }))
    expect(screen.getAllByRole('textbox', { name: 'Group name' })).toHaveLength(
      2
    )
    expect(screen.getAllByRole('spinbutton', { name: 'Ratio' })[1]).toHaveValue(
      0.6
    )
    await user.type(search, 'missing')
    expect(screen.getByText('No results found')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'Add group' }))
    expect(search).toHaveValue('')
    expect(
      screen
        .getAllByRole<HTMLInputElement>('textbox', { name: 'Group name' })
        .map((input) => input.value)
    ).toEqual(['group_1', 'default', 'vip'])
    expect(screen.getAllByRole('spinbutton', { name: 'Ratio' })[2]).toHaveValue(
      0.6
    )
  })

  it('prepends consecutive new groups and saves them without changing existing settings', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(<Fixture onSave={onSave} />)

    await user.click(screen.getByRole('button', { name: 'Add group' }))
    await user.click(screen.getByRole('button', { name: 'Add group' }))
    expect(
      screen
        .getAllByRole<HTMLInputElement>('textbox', { name: 'Group name' })
        .map((input) => input.value)
    ).toEqual(['group_2', 'group_1', 'default', 'vip'])

    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    const saved = onSave.mock.calls[0][0]
    expect(JSON.parse(saved.GroupRatio)).toEqual({
      group_2: 1,
      group_1: 1,
      default: 1,
      vip: 0.8,
    })
    expect(JSON.parse(saved.UserUsableGroups)).toEqual({
      group_2: '',
      group_1: '',
      default: 'Standard access',
      vip: 'Premium access',
    })
    expect(JSON.parse(saved.TopupGroupRatio)).toEqual({ vip: 1.2 })
    expect(saved.AutoGroups).toBe(defaults.AutoGroups)
  })

  it('keeps unfinished visibility rules while switching sections and supports keyboard tabs', async () => {
    const user = userEvent.setup()
    render(
      <Fixture
        initial={{
          GroupSpecialUsableGroup: '{"vip":{"+:default":"Standard"}}',
        }}
      />
    )
    const pricing = screen.getByRole('tab', { name: 'Pricing groups' })
    pricing.focus()
    await user.keyboard('{ArrowRight}{Enter}')
    expect(
      screen.getByRole('tab', { name: 'Special ratio rules' })
    ).toHaveAttribute('aria-selected', 'true')
    expect(
      screen.queryByRole('table', { name: 'Pricing groups' })
    ).not.toBeInTheDocument()
    await user.click(
      screen.getByRole('tab', { name: 'Special usable group rules' })
    )
    await user.click(screen.getByRole('button', { name: 'Add rule' }))
    expect(
      screen.getAllByRole('combobox', { name: 'Group name' })
    ).toHaveLength(2)
    await user.click(pricing)
    await user.click(
      screen.getByRole('tab', { name: 'Special usable group rules' })
    )
    expect(
      screen.getAllByRole('combobox', { name: 'Group name' })
    ).toHaveLength(2)
    const toggle = screen.getByRole('button', { name: 'Rules for vip' })
    await user.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    await user.click(screen.getByRole('button', { name: 'Add rule' }))
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
  })

  it('reorders and removes auto groups with named controls and saves across sections', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(<Fixture onSave={onSave} />)
    await user.click(screen.getByRole('tab', { name: 'Auto group order' }))
    const list = screen.getByRole('list', { name: 'Auto group order' })
    expect(
      screen.getByRole('button', { name: 'Move default up' })
    ).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Move vip down' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Move vip up' }))
    expect(within(list).getAllByRole('listitem')[0]).toHaveTextContent('vip')
    await user.click(
      screen.getByRole('switch', { name: 'Default to auto groups' })
    )
    await user.click(screen.getByRole('button', { name: 'Remove default' }))
    expect(screen.getByRole('button', { name: 'Move vip up' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Move vip down' })).toBeDisabled()
    await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(onSave.mock.calls[0]?.[0]).toEqual(
      expect.objectContaining({
        AutoGroups: '[\n  "vip"\n]',
        DefaultUseAutoGroup: true,
      })
    )
  })

  it('reorders from the drag handle with arrow keys, preserves unknown groups and saves the new order', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(
      <Fixture
        onSave={onSave}
        initial={{
          AutoGroups: '["default","vip","retired"]',
          MaxTokenAutoGroups: 1,
        }}
      />
    )
    await user.click(screen.getByRole('tab', { name: 'Auto group order' }))
    const list = screen.getByRole('list', { name: 'Auto group order' })
    const handle = screen.getByRole('button', {
      name: 'Drag default to reorder',
    })
    handle.focus()
    await user.keyboard('{ArrowUp}')
    expect(within(list).getAllByRole('listitem')[0]).toHaveTextContent(
      'default'
    )
    await user.keyboard('{ArrowDown}{ArrowDown}{ArrowDown}')
    expect(within(list).getAllByRole('listitem')[2]).toHaveTextContent(
      'default'
    )
    expect(handle).toHaveFocus()
    await user.keyboard('{ArrowUp}')
    expect(within(list).getAllByRole('listitem')[1]).toHaveTextContent(
      'default'
    )
    expect(screen.getByText('Not in pricing table')).toBeVisible()
    await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() => expect(onSave).toHaveBeenCalled())
    expect(JSON.parse(onSave.mock.calls[0][0].AutoGroups)).toEqual([
      'vip',
      'default',
      'retired',
    ])
  })

  it('keeps a single auto group unchanged when using its drag handle keyboard controls', async () => {
    const user = userEvent.setup()
    render(<Fixture initial={{ AutoGroups: '["default"]' }} />)
    await user.click(screen.getByRole('tab', { name: 'Auto group order' }))
    const handle = screen.getByRole('button', {
      name: 'Drag default to reorder',
    })
    handle.focus()
    await user.keyboard('{ArrowUp}{ArrowDown}')
    const list = screen.getByRole('list', { name: 'Auto group order' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(1)
    expect(within(list).getByRole('listitem')).toHaveTextContent('default')
    expect(handle).toHaveFocus()
    expect(
      screen.getByRole('button', { name: 'Move default up' })
    ).toBeDisabled()
    expect(
      screen.getByRole('button', { name: 'Move default down' })
    ).toBeDisabled()
  })

  it('opens the auto section and focuses its invalid limit when saving from another section', async () => {
    const user = userEvent.setup()
    const onSave = vi.fn(async (_values: typeof defaults) => {})
    render(<Fixture onSave={onSave} />)
    await user.click(screen.getByRole('tab', { name: 'Auto group order' }))
    fireEvent.change(
      screen.getByRole('spinbutton', {
        name: 'Maximum custom groups per token',
      }),
      { target: { value: '0' } }
    )
    await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    await waitFor(() =>
      expect(
        screen.getByRole('tab', { name: 'Auto group order' })
      ).toHaveAttribute('aria-selected', 'true')
    )
    const input = screen.getByRole('spinbutton', {
      name: 'Maximum custom groups per token',
    })
    expect(input).toHaveAttribute('aria-invalid', 'true')
    await waitFor(() => expect(input).toHaveFocus())
    expect(screen.getByText('Enter a positive integer')).toBeVisible()
    expect(onSave).not.toHaveBeenCalled()
  })

  it('shows empty state guidance and disables save during a pending request', async () => {
    const user = userEvent.setup()
    render(
      <Fixture
        isSaving
        initial={{
          GroupRatio: '{}',
          TopupGroupRatio: '{}',
          UserUsableGroups: '{}',
          AutoGroups: '[]',
        }}
      />
    )
    expect(
      screen.getByText('No groups yet. Add a group to get started.')
    ).toBeVisible()
    expect(screen.getByRole('button', { name: 'Saving...' })).toBeDisabled()
    await user.click(screen.getByRole('tab', { name: 'Special ratio rules' }))
    expect(
      screen.getByText('Base group ratios apply until you add an override.')
    ).toBeVisible()
    await user.click(screen.getByRole('tab', { name: 'Auto group order' }))
    expect(screen.getByText('No auto groups configured')).toBeVisible()
  })

  it('preserves pricing edits when switching between visual and JSON editors', async () => {
    const user = userEvent.setup()
    render(<Fixture />)
    await user.clear(
      screen.getAllByRole('textbox', { name: 'Group description' })[1]
    )
    await user.type(
      screen.getAllByRole('textbox', { name: 'Group description' })[1],
      'Updated description'
    )
    await user.click(screen.getByRole('button', { name: 'Switch to JSON' }))
    await user.click(screen.getByRole('button', { name: 'Switch to Visual' }))
    expect(
      screen.getAllByRole('textbox', { name: 'Group description' })[1]
    ).toHaveValue('Updated description')
  })
})

it('saves rank, non-global descriptions and manual drafts in one pricing batch', async () => {
  vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
  const user = userEvent.setup()
  const initial = {
    ...defaults,
    UserUsableGroups: '{"default":"Standard access"}',
    GroupSpecialUsableGroup: '{"vip":{"+:default":"Standard"}}',
  }
  const { rerender } = render(<RatioCardFixture groupDefaults={initial} />)
  await user.click(
    screen.getByRole('tab', { name: 'Special usable group rules' })
  )
  const description = screen.getByRole('textbox', { name: 'Description' })
  await user.clear(description)
  await user.type(description, 'Draft access')
  await user.click(screen.getByRole('button', { name: 'Add rule' }))
  await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
  await user.click(screen.getByRole('button', { name: 'Move vip up' }))
  await user.type(
    screen.getAllByRole('textbox', { name: 'Group description' })[0],
    'Members only'
  )
  expect(api.put).not.toHaveBeenCalled()
  rerender(<RatioCardFixture groupDefaults={{ ...initial }} />)
  expect(screen.getAllByRole('textbox', { name: 'Group name' })[0]).toHaveValue(
    'vip'
  )
  await user.click(
    screen.getByRole('tab', { name: 'Special usable group rules' })
  )
  expect(
    screen
      .getAllByRole<HTMLInputElement>('textbox', { name: 'Description' })
      .map((input) => input.value)
  ).toEqual(['Draft access', ''])
  expect(screen.getAllByRole('combobox', { name: 'Group name' })).toHaveLength(
    2
  )
  await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
  await user.click(screen.getByRole('button', { name: 'Save group settings' }))
  await waitFor(() => expect(api.put).toHaveBeenCalledTimes(1))
  expect(api.put).toHaveBeenCalledWith('/api/option/batch', {
    options: [
      { key: 'GroupDescriptions', value: '{"vip":"Members only"}' },
      { key: 'GroupLevels', value: '{"vip":1,"default":2}' },
      {
        key: 'group_ratio_setting.group_special_usable_group',
        value: '{"vip":{"+:default":"Draft access"}}',
      },
    ],
  })
  await user.click(
    screen.getByRole('tab', { name: 'Special usable group rules' })
  )

  rerender(
    <RatioCardFixture
      groupDefaults={{
        ...initial,
        GroupSpecialUsableGroup: '{"vip":{"+:default":"Updated on server"}}',
      }}
    />
  )
  await waitFor(() =>
    expect(screen.getByRole('textbox', { name: 'Description' })).toHaveValue(
      'Updated on server'
    )
  )
})

it('loads manual visibility rules received after mount and preserves every rule on edit', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  const { rerender } = render(
    <GroupSpecialUsableRulesEditor
      value='{}'
      groupOptions={['default', 'vip', 'svip']}
      onChange={onChange}
    />
  )
  expect(
    screen.getByText('No rules yet. Add a group below to get started.')
  ).toBeVisible()

  rerender(
    <GroupSpecialUsableRulesEditor
      value='{"vip":{"-:default":"remove","+:svip":"Special access"}}'
      groupOptions={['default', 'vip', 'svip']}
      onChange={onChange}
    />
  )
  const description = await screen.findByRole('textbox', {
    name: 'Description',
  })
  expect(description).toHaveValue('Special access')
  expect(screen.getByText('Hidden')).toBeVisible()
  await user.clear(description)
  await user.type(description, 'Updated access')
  expect(JSON.parse(onChange.mock.lastCall?.[0])).toEqual({
    vip: { '-:default': 'remove', '+:svip': 'Updated access' },
  })
})

it('keeps unfinished manual rules when the parent echoes the current serialized value', async () => {
  const user = userEvent.setup()
  const onChange = vi.fn()
  const { rerender } = render(
    <GroupSpecialUsableRulesEditor
      value='{"vip":{"default":"Standard"}}'
      groupOptions={['default', 'vip']}
      onChange={onChange}
    />
  )
  await user.click(screen.getByRole('button', { name: 'Add rule' }))
  const echoedValue = onChange.mock.lastCall?.[0]
  expect(JSON.parse(echoedValue)).toEqual({
    vip: { '+:default': 'Standard' },
  })
  rerender(
    <GroupSpecialUsableRulesEditor
      value={echoedValue}
      groupOptions={['default', 'vip']}
      onChange={onChange}
    />
  )
  expect(screen.getAllByRole('combobox', { name: 'Group name' })).toHaveLength(
    2
  )
})

// Mirrors the preview endpoint: the visible list is filtered by the ratio
// draft and labelled by the same resolver order as the save (manual label,
// rule label of the selected user group, explicit description).
function previewResponse(body: Record<string, any>) {
  const ratios: Record<string, number> = body.group_ratio ?? {}
  const labels: Record<string, string> = {
    auto: 'Auto',
    ...(body.usable_groups ?? {}),
  }
  const rules = (body.special_groups ?? {})[body.user_group] ?? {}
  for (const [rule, label] of Object.entries(rules)) {
    if (rule.startsWith('-:')) continue
    const group = rule.startsWith('+:') ? rule.slice(2) : rule
    labels[group] = String(label)
  }
  for (const [group, label] of Object.entries(body.descriptions ?? {})) {
    if (String(label).trim()) labels[group] = String(label)
  }
  const groups = ['auto', 'default', 'staff', 'extra', 'vip'].filter(
    (group) =>
      (group === 'auto'
        ? Boolean(body.usable_groups?.auto)
        : Object.hasOwn(ratios, group)) &&
      (!Object.hasOwn(rules, `-:${group}`) || false)
  )
  return {
    groups,
    descriptions: Object.fromEntries(
      groups.map((group) => [group, labels[group] ?? group])
    ),
  }
}

it('previews the current pricing draft and hides stale results after reordering', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => ({
    data: { success: true, data: previewResponse(body as Record<string, any>) },
  }))
  render(
    <Fixture
      initial={{
        GroupSpecialUsableGroup: '{"vip":{"-:default":"remove"}}',
      }}
    />
  )
  await user.click(
    screen.getByRole('tab', { name: 'Special usable group rules' })
  )
  expect(screen.getByText('Hidden')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: 'Preview visible groups' })
  ).not.toBeInTheDocument()
  await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
  expect(screen.queryByText('Save group levels')).not.toBeInTheDocument()
  expect(screen.queryByText(/Global manual grants:/)).not.toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Move vip up' }))
  await user.click(
    screen.getByRole('combobox', { name: 'Select user group to preview' })
  )
  await user.click(screen.getByRole('option', { name: 'vip' }))
  await user.click(
    screen.getByRole('button', { name: 'Preview visible groups' })
  )
  expect(await screen.findByRole('status')).toHaveTextContent('Premium access')
  expect(api.post).toHaveBeenCalledWith('/api/group/preview', {
    user_group: 'vip',
    levels: { vip: 1, default: 2 },
    usable_groups: { default: 'Standard access', vip: 'Premium access' },
    descriptions: {},
    special_groups: { vip: { '-:default': 'remove' } },
    group_ratio: { default: 1, vip: 0.8 },
  })
  await user.click(screen.getByRole('button', { name: 'Move vip down' }))
  expect(screen.queryByRole('status')).not.toBeInTheDocument()
})

it('shows the explicit description draft in the preview label', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => ({
    data: { success: true, data: previewResponse(body as Record<string, any>) },
  }))
  render(
    <Fixture
      initial={{
        GroupDescriptions: '{"vip":"Independent Premium"}',
        GroupSpecialUsableGroup: '{"vip":{"-:default":"remove"}}',
      }}
    />
  )
  await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
  await user.click(
    screen.getByRole('combobox', { name: 'Select user group to preview' })
  )
  await user.click(screen.getByRole('option', { name: 'vip' }))
  await user.click(
    screen.getByRole('button', { name: 'Preview visible groups' })
  )
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Independent Premium'
  )
  expect(api.post).toHaveBeenCalledWith('/api/group/preview', {
    user_group: 'vip',
    levels: { default: 0, vip: 1 },
    usable_groups: { default: 'Standard access', vip: 'Premium access' },
    descriptions: { vip: 'Independent Premium' },
    special_groups: { vip: { '-:default': 'remove' } },
    group_ratio: { default: 1, vip: 0.8 },
  })
})

it('previews a ranked group without a ratio row and an unsaved new group', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => ({
    data: { success: true, data: previewResponse(body as Record<string, any>) },
  }))
  render(
    <Fixture
      initial={{
        GroupRatio: '{"default":1}',
        // An empty saved top-up table makes the new row a genuine new group.
        TopupGroupRatio: '{}',
        UserUsableGroups: '{"default":"Standard access"}',
        GroupLevels: '{"default":1,"staff":2}',
        GroupSpecialUsableGroup: '{}',
      }}
    />
  )
  await user.click(screen.getByRole('tab', { name: 'Pricing groups' }))
  await user.click(screen.getByRole('button', { name: 'Add group' }))
  const names = screen.getAllByRole('textbox', { name: 'Group name' })
  await user.clear(names[0])
  await user.type(names[0], 'vip')
  await user.click(
    screen.getByRole('combobox', { name: 'Select user group to preview' })
  )
  await user.click(screen.getByRole('option', { name: 'staff' }))
  await user.click(
    screen.getByRole('button', { name: 'Preview visible groups' })
  )
  // staff inherits default by rank, but it has no ratio row of its own, so it
  // is not visible; the unsaved vip row has ratio 1 and is granted, labelled by
  // its own group name because it has no label yet.
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Standard access, vip'
  )
  expect(api.post).toHaveBeenCalledWith('/api/group/preview', {
    user_group: 'staff',
    levels: { default: 1, staff: 2 },
    usable_groups: { default: 'Standard access', vip: '' },
    descriptions: {},
    special_groups: {},
    group_ratio: { default: 1, vip: 1 },
  })
})

it('previews an unsaved ratio draft with the saved labels and options, and hides the stale result after an edit', async () => {
  const user = userEvent.setup()
  const preview = vi
    .spyOn(api, 'post')
    .mockImplementation(async (_url, body) => {
      const request = body as Record<string, any>
      return {
        data: { success: true, data: previewResponse(request) },
      }
    })
  render(
    <RatioCardFixture
      groupDefaults={{
        ...defaults,
        GroupRatio: '{"default":1}',
        GroupLevels: '{"default":0}',
        UserUsableGroups: '{"default":"Standard access"}',
        GroupSpecialUsableGroup: '{}',
      }}
    />
  )
  await user.click(screen.getByRole('button', { name: 'Add group' }))
  const names = screen.getAllByRole<HTMLInputElement>('textbox', {
    name: 'Group name',
  })
  expect(names[0]).toHaveValue('group_1')
  await user.clear(names[0])
  await user.type(names[0], 'vip')
  expect(preview).not.toHaveBeenCalled()
  await user.click(
    screen.getByRole('combobox', { name: 'Select user group to preview' })
  )
  await user.click(screen.getByRole('option', { name: 'default' }))
  await user.click(
    screen.getByRole('button', { name: 'Preview visible groups' })
  )
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Standard access, vip'
  )
  expect(preview).toHaveBeenCalledWith('/api/group/preview', {
    user_group: 'default',
    levels: { default: 0 },
    usable_groups: { default: 'Standard access', vip: '' },
    descriptions: {},
    special_groups: {},
    group_ratio: { default: 1, vip: 1 },
  })
  await user.clear(names[0])
  await user.type(names[0], 'guest')
  expect(screen.queryByRole('status')).not.toBeInTheDocument()
})

it('keeps the authorized auto group and rule labels in the preview', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => ({
    data: { success: true, data: previewResponse(body as Record<string, any>) },
  }))
  render(
    <Fixture
      initial={{
        GroupRatio: '{"default":1}',
        TopupGroupRatio: '{}',
        GroupLevels: '{"default":0}',
        UserUsableGroups:
          '{"auto":"Auto","default":"Standard access","vip":"Legacy"}',
        GroupSpecialUsableGroup: '{"default":{"+:vip":"Rule"}}',
      }}
    />
  )
  await user.click(
    screen.getByRole('combobox', { name: 'Select user group to preview' })
  )
  await user.click(screen.getByRole('option', { name: 'default' }))
  await user.click(
    screen.getByRole('button', { name: 'Preview visible groups' })
  )
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Auto, Standard access'
  )
  expect(api.post).toHaveBeenCalledWith('/api/group/preview', {
    user_group: 'default',
    levels: { default: 0 },
    usable_groups: {
      auto: 'Auto',
      default: 'Standard access',
      vip: 'Legacy',
    },
    descriptions: {},
    special_groups: { default: { '+:vip': 'Rule' } },
    group_ratio: { default: 1 },
  })
})

it('labels a rule-granted group with its rule label unless a description overrides it', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => ({
    data: { success: true, data: previewResponse(body as Record<string, any>) },
  }))
  render(
    <Fixture
      initial={{
        GroupRatio: '{"default":1,"vip":0.8}',
        TopupGroupRatio: '{"vip":1.2}',
        UserUsableGroups: '{"default":"Standard access","vip":"Legacy"}',
        GroupDescriptions: '{}',
        GroupSpecialUsableGroup: '{"default":{"+:vip":"Rule"}}',
      }}
    />
  )
  await user.click(
    screen.getByRole('combobox', { name: 'Select user group to preview' })
  )
  await user.click(screen.getByRole('option', { name: 'default' }))
  await user.click(
    screen.getByRole('button', { name: 'Preview visible groups' })
  )
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Standard access, Rule'
  )
  // A row edit invalidates the result computed from the previous draft.
  await user.type(
    screen.getAllByRole('textbox', { name: 'Group description' })[1],
    '!'
  )
  expect(screen.queryByRole('status')).not.toBeInTheDocument()
  await user.clear(
    screen.getAllByRole('textbox', { name: 'Group description' })[1]
  )
  await user.type(
    screen.getAllByRole('textbox', { name: 'Group description' })[1],
    'Rule'
  )
  expect(screen.queryByRole('status')).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('button', { name: 'Preview visible groups' })
  )
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Standard access, Rule'
  )
})

it('clearing a saved description previews the rule label and saves it through the real card', async () => {
  const user = userEvent.setup()
  vi.spyOn(api, 'post').mockImplementation(async (_url, body) => ({
    data: { success: true, data: previewResponse(body as Record<string, any>) },
  }))
  const put = vi
    .spyOn(api, 'put')
    .mockResolvedValue({ data: { success: true } })
  render(
    <RatioCardFixture
      groupDefaults={{
        ...defaults,
        GroupRatio: '{"default":1,"vip":0.8}',
        TopupGroupRatio: '{"vip":1.2}',
        UserUsableGroups: '{"default":"Standard access","vip":"Legacy"}',
        GroupDescriptions: '{"vip":"Independent"}',
        GroupSpecialUsableGroup: '{"default":{"+:vip":"Rule"}}',
      }}
    />
  )
  const description = screen.getAllByRole('textbox', {
    name: 'Group description',
  })[1]
  expect(description).toHaveValue('Independent')
  await user.click(
    screen.getByRole('combobox', { name: 'Select user group to preview' })
  )
  await user.click(screen.getByRole('option', { name: 'default' }))
  await user.click(
    screen.getByRole('button', { name: 'Preview visible groups' })
  )
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Standard access, Independent'
  )
  await user.clear(description)
  // The cleared draft is an explicit empty description: the saved one is not
  // resurrected and the rule label is what the save will show.
  expect(screen.queryByRole('status')).not.toBeInTheDocument()
  await user.click(
    screen.getByRole('button', { name: 'Preview visible groups' })
  )
  expect(await screen.findByRole('status')).toHaveTextContent(
    'Standard access, Rule'
  )
  await user.click(screen.getByRole('button', { name: 'Save group settings' }))
  await waitFor(() => expect(put).toHaveBeenCalled())
  const saved = put.mock.calls.flatMap(
    (call) =>
      (call[1] as { options?: Array<{ key: string; value: string }> })
        .options ?? []
  )
  expect(saved).toContainEqual(
    expect.objectContaining({ key: 'GroupDescriptions' })
  )
  const groupDescriptions = saved.find(
    (item) => item.key === 'GroupDescriptions'
  )
  expect(JSON.parse(groupDescriptions?.value ?? '')).toEqual({})
})
it('sorts legacy levels, excludes auto and keeps full-list positions while filtering', async () => {
  const user = userEvent.setup()
  const onSave = vi.fn(async (_values: typeof defaults) => {})
  render(
    <Fixture
      initial={{
        GroupRatio: '{"auto":1,"default":1,"vip":0.8,"guest":1}',
        GroupLevels: '{"default":99,"vip":-3,"retired":10}',
      }}
      onSave={onSave}
    />
  )
  const table = within(screen.getByRole('table', { name: 'Pricing groups' }))
  const headers = table.getAllByRole('columnheader')
  expect(headers[0]).toHaveTextContent('Level')
  expect(headers[1]).toHaveTextContent('Group name')
  expect(
    table
      .getAllByRole<HTMLInputElement>('textbox', { name: 'Group name' })
      .map((input) => input.value)
  ).toEqual(['vip', 'default', 'guest', 'auto'])
  const rows = table.getAllByRole('row').slice(1)
  expect(
    rows.map((row) => within(row).getAllByRole('cell')[0].textContent)
  ).toEqual(['1', '2', '3', '-'])
  for (const name of [
    'Move vip up',
    'Move guest down',
    'Move auto up',
    'Move auto down',
  ]) {
    // Row actions stay focusable when unavailable, so their hint can be read.
    expect(table.getByRole('button', { name })).toHaveAttribute(
      'aria-disabled',
      'true'
    )
  }
  const search = screen.getByRole('textbox', {
    name: 'Search groups by name or description',
  })
  await user.type(search, 'Standard')
  expect(table.getAllByRole('cell')[0]).toHaveTextContent('2')
  expect(
    table.getByRole('button', { name: 'Move default up' })
  ).toHaveAttribute('aria-disabled', 'true')
  expect(
    table.getByRole('button', { name: 'Move default down' })
  ).toHaveAttribute('aria-disabled', 'true')
  await user.clear(search)
  const move = table.getByRole('button', { name: 'Move default up' })
  move.focus()
  await user.keyboard('{Enter}')
  expect(table.getAllByRole('textbox', { name: 'Group name' })[0]).toHaveValue(
    'default'
  )
  await user.click(screen.getByRole('button', { name: 'Save group settings' }))
  await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
  const saved = onSave.mock.calls[0][0]
  expect(JSON.parse(saved.GroupLevels)).toEqual({
    default: 1,
    vip: 2,
    guest: 3,
    retired: 10,
  })
  expect(saved.GroupRatio).toBe('{"auto":1,"default":1,"vip":0.8,"guest":1}')
  expect(saved.AutoGroups).toBe(defaults.AutoGroups)
})

it('keeps legacy labels when unchecking a grant and shows independent descriptions in details', async () => {
  const user = userEvent.setup()
  const onSave = vi.fn(async (_values: typeof defaults) => {})
  render(
    <Fixture
      initial={{
        GroupDescriptions: '{"vip":"Existing label","unknown":"Keep me"}',
      }}
      onSave={onSave}
    />
  )
  const fields = screen.getAllByRole('textbox', { name: 'Group description' })
  expect(fields[0]).toHaveValue('Standard access')
  expect(fields[1]).toHaveValue('Existing label')
  await user.click(
    screen.getAllByRole('checkbox', { name: 'Global default visible' })[0]
  )
  expect(fields[0]).toBeEnabled()
  expect(fields[0]).toHaveValue('Standard access')
  await user.click(screen.getAllByRole('button', { name: 'Details' })[0])
  const detail = within(await screen.findByRole('dialog'))
  expect(detail.getByText('Standard access')).toBeVisible()
  expect(detail.getByText('No')).toBeVisible()
  await user.keyboard('{Escape}')
  await user.click(screen.getByRole('button', { name: 'Save group settings' }))
  await waitFor(() => expect(onSave).toHaveBeenCalledTimes(1))
  const saved = onSave.mock.calls[0][0]
  expect(JSON.parse(saved.UserUsableGroups)).toEqual({ vip: 'Premium access' })
  expect(JSON.parse(saved.GroupDescriptions)).toEqual({
    default: 'Standard access',
    vip: 'Existing label',
    unknown: 'Keep me',
  })
  expect(saved.GroupLevels).toBe(defaults.GroupLevels)
})

it.each(['{"vip":1.5}', '{"auto":1}', '{"vip":2147483648}', 'null'])(
  'blocks invalid draft levels %s without submitting the other fields',
  async (GroupLevels) => {
    const user = userEvent.setup()
    vi.spyOn(api, 'put').mockResolvedValue({ data: { success: true } })
    render(<RatioCardFixture groupDefaults={{ ...defaults, GroupLevels }} />)
    await user.click(
      screen.getByRole('button', { name: 'Save group settings' })
    )
    expect(
      await screen.findByText('Group levels must map group names to integers')
    ).toBeVisible()
    expect(api.put).not.toHaveBeenCalled()
  }
)

it.each(['{"vip":1}', '{"vip":null}'])(
  'keeps the JSON draft and shows a validation error for %s instead of rendering the visual editor',
  async (GroupDescriptions) => {
    const user = userEvent.setup()
    render(<RatioCardFixture groupDefaults={{ ...defaults }} />)
    await user.click(screen.getByRole('button', { name: 'Switch to JSON' }))
    const field = screen.getByRole('textbox', { name: 'Group descriptions' })
    fireEvent.input(field, { target: { value: GroupDescriptions } })
    await user.click(screen.getByRole('button', { name: 'Switch to Visual' }))
    expect(
      await screen.findByText(
        'Group descriptions must map group names to strings'
      )
    ).toBeVisible()
    expect(
      screen.getByRole('textbox', { name: 'Group descriptions' })
    ).toHaveValue(GroupDescriptions)
    expect(
      screen.queryByRole('textbox', { name: 'Group description' })
    ).not.toBeInTheDocument()
    fireEvent.input(field, { target: { value: '{"vip":"Premium"}' } })
    await user.click(screen.getByRole('button', { name: 'Switch to Visual' }))
    expect(
      screen.getAllByRole('textbox', { name: 'Group description' })[1]
    ).toHaveValue('Premium')
  }
)
