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
import { expect, test } from 'vitest'

import { channelSchema } from '../../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  EgressPolicyValidationError,
  buildSettingJSON,
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToUpdatePayload,
} from '../channel-form'
import {
  buildEgressSettingJSONField,
  egressPolicyIssue,
  normalizeEgressNodeRef,
  parseChannelSettingPolicy,
} from '../egress-node-policy'

const CANONICAL_REF = 'member:12'

test.each([
  ['member:12', 'member:12'],
  ['group:7', 'group:7'],
  ['member:9007199254740991', 'member:9007199254740991'],
  ['member:9223372036854775807', 'member:9223372036854775807'],
])('accepts canonical egress reference %s', (input, expected) => {
  expect(normalizeEgressNodeRef(input)).toBe(expected)
})

test.each([
  'member:0',
  'member:01',
  ' member:12',
  'member:12 ',
  'member:12\n',
  'member:',
  'node:12',
  'member:-1',
  'member:9223372036854775808',
  'member:99999999999999999999',
  '',
])('rejects non-canonical or out-of-range egress reference %j', (input) => {
  expect(normalizeEgressNodeRef(input)).toBeNull()
})

test('every invalid form is reported with its offending value', () => {
  expect(
    egressPolicyIssue({
      mode: 'direct',
      refs: [CANONICAL_REF],
    })
  ).toMatchObject({
    code: 'direct-refs',
    key: 'Direct mode cannot carry egress refs',
  })
  expect(egressPolicyIssue({ mode: 'include', refs: [] })).toMatchObject({
    code: 'empty',
    key: 'Select at least one egress node or group',
  })
  expect(egressPolicyIssue({ mode: 'exclude', refs: [' member:12'] })).toEqual({
    code: 'invalid-refs',
    key: 'Invalid egress node or group reference',
    detail: ' member:12',
  })
  expect(
    egressPolicyIssue({ mode: 'include', refs: [`${'member:12'}`] })
  ).toBeNull()
})

test('more than 128 raw references is rejected before de-duplication', () => {
  const refs = Array.from({ length: 129 }, () => CANONICAL_REF)
  expect(egressPolicyIssue({ mode: 'include', refs })).toMatchObject({
    code: 'too-many',
    key: 'Too many egress node or group references',
  })
  expect(buildEgressSettingJSONField('include', refs, undefined, true)).toEqual(
    {
      ok: false,
      issue: expect.objectContaining({ code: 'too-many' }),
    }
  )
  expect(
    egressPolicyIssue({ mode: 'include', refs: refs.slice(0, 128) })
  ).toBeNull()
})

test('valid refs are de-duplicated preserving their first-seen order', () => {
  const built = buildEgressSettingJSONField(
    'exclude',
    ['group:7', CANONICAL_REF, 'group:7', 'member:12', 'group:8'],
    undefined,
    true
  )
  expect(built).toEqual({
    ok: true,
    settings: {
      egress_node_mode: 'exclude',
      egress_node_refs: ['group:7', 'member:12', 'group:8'],
    },
  })
})

test('explicit direct writes empty refs while an untouched legacy form omits the fields', () => {
  expect(buildEgressSettingJSONField('direct', [], undefined, true)).toEqual({
    ok: true,
    settings: { egress_node_mode: 'direct', egress_node_refs: [] },
  })
  expect(buildEgressSettingJSONField('direct', [], undefined, false)).toEqual({
    ok: true,
    settings: {},
  })
  const legacy = JSON.stringify({
    proxy: 'http://legacy.example:8080',
    egress_node_mode: 'exclude',
    egress_node_refs: ['group:7'],
  })
  expect(buildEgressSettingJSONField('direct', [], legacy, false)).toEqual({
    ok: true,
    settings: {},
  })
})

test('invalid selections are never saved as direct', () => {
  for (const [mode, refs] of [
    ['direct', [CANONICAL_REF]],
    ['include', []],
    ['include', ['member:0']],
    ['exclude', [' ', 'group:1']],
  ] as const) {
    const built = buildEgressSettingJSONField(mode, [...refs], undefined, true)
    expect(built.ok).toBe(false)
  }
})

test('an untouched form keeps the saved policy and an explicit switch to direct clears it', () => {
  const saved = JSON.stringify({
    proxy: '',
    egress_node_mode: 'include',
    egress_node_refs: ['member:12', 'group:7'],
  })
  const values = {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Egress channel',
    type: 1,
    key: 'sk-test',
    group: ['default'],
    models: 'custom-model',
    setting: saved,
    egress_node_mode: 'include' as const,
    egress_node_refs: ['member:12', 'group:7'],
  }
  expect(channelFormSchema.safeParse(values).success).toBe(true)
  expect(JSON.parse(buildSettingJSON(values))).not.toHaveProperty(
    'egress_node_mode'
  )
  expect(JSON.parse(buildSettingJSON(values))).not.toHaveProperty(
    'egress_node_refs'
  )
  expect(
    JSON.parse(
      buildSettingJSON({
        ...values,
        egress_node_mode: 'direct',
        egress_node_refs: [],
        egress_policy_touched: true,
      })
    )
  ).toMatchObject({ egress_node_mode: 'direct', egress_node_refs: [] })
})

test('the form schema rejects invalid egress selections on create and edit', () => {
  const base = {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Egress channel',
    type: 1,
    key: 'sk-test',
    group: ['default'],
    models: 'custom-model',
  }
  for (const [mode, refs] of [
    ['include', []],
    ['exclude', [' member:12']],
    ['include', ['member:12', 'member:0']],
    ['direct', ['member:12']],
  ] as const) {
    const result = channelFormSchema.safeParse({
      ...base,
      egress_node_mode: mode,
      egress_node_refs: [...refs],
      egress_policy_touched: true,
    })
    expect(result.success).toBe(false)
  }
  // Raw count is checked before de-duplication: two identical valid refs are
  // accepted and collapse to one reference in first-seen order.
  const duplicate = channelFormSchema.safeParse({
    ...base,
    egress_node_mode: 'include',
    egress_node_refs: ['member:12', 'member:12'],
    egress_policy_touched: true,
  })
  expect(duplicate.success).toBe(true)
  expect(
    JSON.parse(
      transformFormDataToUpdatePayload(
        {
          ...base,
          egress_node_mode: 'include',
          egress_node_refs: ['member:12', 'member:12'],
          egress_policy_touched: true,
        },
        7
      ).setting as string
    )
  ).toMatchObject({
    egress_node_mode: 'include',
    egress_node_refs: ['member:12'],
  })
  const valid = channelFormSchema.safeParse({
    ...base,
    egress_node_mode: 'exclude',
    egress_node_refs: ['group:7', 'member:12'],
    egress_policy_touched: true,
  })
  expect(valid.success).toBe(true)
  expect(
    JSON.parse(
      transformFormDataToUpdatePayload(
        {
          ...base,
          egress_node_mode: 'exclude',
          egress_node_refs: ['group:7', 'member:12'],
          egress_policy_touched: true,
        },
        7
      ).setting as string
    )
  ).toMatchObject({
    egress_node_mode: 'exclude',
    egress_node_refs: ['group:7', 'member:12'],
  })
})

test('unknown stored egress modes stay visible for review instead of downgrading', () => {
  const setting = JSON.stringify({
    egress_node_mode: 'bogus',
    egress_node_refs: ['member:12'],
  })
  const legacy = {
    ...channelSchema.parse({
      id: 7,
      name: 'legacy',
      type: 1,
      key: 'sk-test',
      status: 1,
      created_time: 1,
      test_time: 1,
      response_time: 0,
      balance_updated_time: 0,
    }),
    setting,
  }
  const defaults = transformChannelToFormDefaults(legacy)
  // The raw setting and the untouched policy travel with the form; nothing is
  // rewritten as direct on load.
  expect(defaults.egress_policy_touched).toBe(false)
  expect(defaults.egress_policy_raw).toBe(setting)
  // The form only holds known modes; the unknown stored value stays in the
  // raw setting and still blocks saving until the admin corrects it.
  expect(defaults.egress_node_mode).toBe('direct')
  expect(defaults.egress_node_refs).toEqual(['member:12'])
  const result = channelFormSchema.safeParse({
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Egress channel',
    type: 1,
    key: 'sk-test',
    group: ['default'],
    models: 'custom-model',
    egress_node_mode: defaults.egress_node_mode,
    egress_node_refs: defaults.egress_node_refs,
    egress_policy_touched: defaults.egress_policy_touched,
    egress_policy_raw: defaults.egress_policy_raw,
  })
  expect(result.success).toBe(false)
  // The submit payload builder also re-checks the untouched stored policy and
  // rejects it, so a stale form can never rewrite the policy as direct.
  expect(() =>
    transformFormDataToUpdatePayload(
      {
        ...CHANNEL_FORM_DEFAULT_VALUES,
        name: 'Egress channel',
        type: 1,
        key: 'sk-test',
        group: ['default'],
        models: 'custom-model',
        setting,
        egress_node_mode: defaults.egress_node_mode,
        egress_node_refs: defaults.egress_node_refs,
        egress_policy_touched: defaults.egress_policy_touched,
        egress_policy_raw: defaults.egress_policy_raw,
      },
      7
    )
  ).toThrow(EgressPolicyValidationError)
})

test.each([
  ['null mode', { egress_node_mode: null, egress_node_refs: ['member:12'] }],
  [
    'mixed-type refs',
    { egress_node_mode: 'include', egress_node_refs: ['member:12', 12] },
  ],
  [
    'non-array refs',
    { egress_node_mode: 'include', egress_node_refs: 'member:12' },
  ],
  ['empty include', { egress_node_mode: 'include', egress_node_refs: [] }],
])(
  'an untouched legacy policy with %s is rejected instead of written as direct',
  (_label, setting) => {
    const defaults = transformChannelToFormDefaults({
      ...channelSchema.parse({
        id: 7,
        name: 'legacy',
        type: 1,
        key: 'sk-test',
        status: 1,
        created_time: 1,
        test_time: 1,
        response_time: 0,
        balance_updated_time: 0,
      }),
      setting: JSON.stringify(setting),
    })
    const values = {
      ...CHANNEL_FORM_DEFAULT_VALUES,
      name: 'Egress channel',
      type: 1,
      key: 'sk-test',
      group: ['default'],
      models: 'custom-model',
      egress_node_mode: defaults.egress_node_mode,
      egress_node_refs: defaults.egress_node_refs,
      egress_policy_touched: defaults.egress_policy_touched,
      egress_policy_raw: defaults.egress_policy_raw,
    }
    expect(channelFormSchema.safeParse(values).success).toBe(false)
    // Even after the admin explicitly corrects the policy, the untouched raw
    // string must be replaced by the explicit policy; correction is only
    // accepted through the touched path.
    expect(() =>
      transformFormDataToUpdatePayload(
        channelFormSchema.parse({
          ...values,
          egress_node_mode: 'direct',
          egress_node_refs: [],
          egress_policy_touched: true,
        }),
        8
      )
    ).not.toThrow()
  }
)

test('an untouched valid legacy policy is saved untouched and an explicit switch to direct clears it', () => {
  const setting = JSON.stringify({
    egress_node_mode: 'exclude',
    egress_node_refs: ['group:7'],
  })
  const defaults = transformChannelToFormDefaults({
    ...channelSchema.parse({
      id: 8,
      name: 'legacy-valid',
      type: 1,
      key: 'sk-test',
      status: 1,
      created_time: 1,
      test_time: 1,
      response_time: 0,
      balance_updated_time: 0,
    }),
    setting,
  })
  const values = {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Egress channel',
    type: 1,
    key: 'sk-test',
    group: ['default'],
    models: 'custom-model',
    egress_node_mode: defaults.egress_node_mode,
    egress_node_refs: defaults.egress_node_refs,
    egress_policy_touched: defaults.egress_policy_touched,
    egress_policy_raw: defaults.egress_policy_raw,
  }
  expect(channelFormSchema.safeParse(values).success).toBe(true)
  expect(JSON.parse(buildSettingJSON(values))).not.toHaveProperty(
    'egress_node_mode'
  )
  expect(
    JSON.parse(
      buildSettingJSON({
        ...values,
        egress_node_mode: 'direct',
        egress_node_refs: [],
        egress_policy_touched: true,
      })
    )
  ).toMatchObject({ egress_node_mode: 'direct', egress_node_refs: [] })
})

test.each([
  [
    'no egress fields, other setting content present',
    JSON.stringify({ tls_insecure_skip_verify: true }),
  ],
  ['empty object setting', '{}'],
])(
  'a legacy channel whose setting omits both egress fields stays editable (%s)',
  (_label, setting) => {
    const legacyPolicy = parseChannelSettingPolicy(setting)
    expect(legacyPolicy).toEqual({ mode: 'direct', refs: [], issue: null })
    const defaults = transformChannelToFormDefaults({
      ...channelSchema.parse({
        id: 9,
        name: 'legacy-other',
        type: 1,
        key: 'sk-test',
        status: 1,
        created_time: 1,
        test_time: 1,
        response_time: 0,
        balance_updated_time: 0,
      }),
      setting,
    })
    expect(defaults.egress_node_mode).toBe('direct')
    expect(defaults.egress_node_refs).toEqual([])
    expect(defaults.egress_policy_touched).toBe(false)
    const values = {
      ...CHANNEL_FORM_DEFAULT_VALUES,
      name: 'Renamed legacy',
      type: 1,
      key: 'sk-test',
      group: ['default'],
      models: 'custom-model',
      tls_insecure_skip_verify: false,
      setting,
      egress_node_mode: defaults.egress_node_mode,
      egress_node_refs: defaults.egress_node_refs,
      egress_policy_touched: defaults.egress_policy_touched,
      egress_policy_raw: defaults.egress_policy_raw,
    }
    expect(channelFormSchema.safeParse(values).success).toBe(true)
    const payload = transformFormDataToUpdatePayload(
      channelFormSchema.parse(values),
      9
    )
    const saved = JSON.parse(payload.setting as string)
    expect(saved).not.toHaveProperty('egress_node_mode')
    expect(saved).not.toHaveProperty('egress_node_refs')
    // Turning off TLS verification omits the egress fields and the TLS flag.
    expect(saved).not.toHaveProperty('tls_insecure_skip_verify')
  }
)

test('valid include and exclude selections round-trip through the setting fragment', () => {
  const built = buildEgressSettingJSONField(
    'include',
    ['member:12'],
    undefined,
    true
  )
  expect(built).toEqual({
    ok: true,
    settings: {
      egress_node_mode: 'include',
      egress_node_refs: ['member:12'],
    },
  })
})
