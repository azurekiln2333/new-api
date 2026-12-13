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
export type SidebarSectionConfig = {
  enabled: boolean
  [key: string]: boolean
}

export type SidebarModulesConfig = Record<string, SidebarSectionConfig>

/** Root sidebar sections after the Access configuration group was removed. */
export const SIDEBAR_MODULES_DEFAULT: SidebarModulesConfig = {
  general: {
    enabled: true,
    dashboard: true,
    token: true,
    playground: true,
  },
  console: {
    enabled: true,
    log: true,
    audit: true,
    midjourney: true,
    task: true,
  },
  'service-status': {
    enabled: true,
    official: true,
    fingerprint: true,
  },
  personal: {
    enabled: true,
    topup: true,
    personal: true,
    security: true,
  },
  admin: {
    enabled: true,
    channel: true,
    models: true,
    redemption: true,
    invitation: true,
    user: true,
    setting: true,
    subscription: true,
  },
}

/** Retired sections that only exist in saved configurations. */
const LEGACY_SECTIONS = new Set(['chat'])
/** Console modules that moved to General or to the Service status section. */
const RELOCATED_CONSOLE_MODULES = ['detail', 'token', 'service-status'] as const

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === 'object' && !Array.isArray(value)
}

function asRecord(value: unknown): Record<string, unknown> | null {
  if (typeof value === 'string') {
    if (!value.trim()) return null
    try {
      return asRecord(JSON.parse(value) as unknown)
    } catch {
      return null
    }
  }
  return isRecord(value) ? value : null
}

function asSection(value: unknown): Record<string, unknown> {
  return isRecord(value) ? value : {}
}

/**
 * Sidebar toggles are stored as booleans, but old configurations also carry
 * string and numeric forms. Anything unrecognized keeps the current value.
 */
function toBoolean(value: unknown, fallback: boolean): boolean {
  if (typeof value === 'boolean') return value
  if (typeof value === 'number') {
    if (value === 1) return true
    if (value === 0) return false
  }
  if (typeof value === 'string') {
    const normalized = value.trim().toLowerCase()
    if (normalized === 'true' || normalized === '1') return true
    if (normalized === 'false' || normalized === '0') return false
  }
  return fallback
}

function cloneSection(section: SidebarSectionConfig): SidebarSectionConfig {
  return { ...section }
}

function mergeKnownModules(
  defaults: SidebarSectionConfig,
  raw: Record<string, unknown>
): SidebarSectionConfig {
  const merged = cloneSection(defaults)
  for (const [moduleKey, moduleValue] of Object.entries(raw)) {
    if (moduleKey === 'enabled') continue
    if (!Object.hasOwn(defaults, moduleKey)) continue
    merged[moduleKey] = toBoolean(moduleValue, defaults[moduleKey])
  }
  return merged
}

/**
 * Tokens, the dashboard and Service status were console modules before they
 * became their own sidebar entries. A saved console configuration still gates
 * them, so read the same switches under their previous names.
 */
function migrateRelocatedConsoleModules(
  result: SidebarModulesConfig,
  raw: Record<string, unknown>
): void {
  const consoleRaw = asSection(raw.console)
  const generalRaw = asSection(raw.general)
  const consoleEnabled = toBoolean(consoleRaw.enabled, true)

  if (!Object.hasOwn(generalRaw, 'dashboard')) {
    result.general.dashboard =
      consoleEnabled && toBoolean(consoleRaw.detail, true)
  }
  if (!Object.hasOwn(generalRaw, 'token')) {
    result.general.token = consoleEnabled && toBoolean(consoleRaw.token, true)
  }
  // Only the section switch migrates. Missing children keep their independent
  // defaults so turning the section back on cannot manufacture child denials.
  if (!Object.hasOwn(raw, 'service-status')) {
    result['service-status'].enabled =
      consoleEnabled && toBoolean(consoleRaw['service-status'], true)
  }
}

/**
 * Normalize a saved `SidebarModulesAdmin` value into the current sidebar shape.
 *
 * The removed Access configuration section retains only its hidden route
 * policy, and a disabled legacy `chat` section no longer hides Playground:
 * Playground now lives in General where its own `playground` switch decides.
 */
export function parseSidebarModules(value: unknown): SidebarModulesConfig {
  const raw = asRecord(value) ?? {}
  const generalRaw = asSection(raw.general)
  const result: SidebarModulesConfig = {}

  for (const [sectionKey, defaults] of Object.entries(
    SIDEBAR_MODULES_DEFAULT
  )) {
    const sectionRaw = asSection(raw[sectionKey])
    const merged: SidebarSectionConfig = {
      ...mergeKnownModules(defaults, sectionRaw),
      enabled: toBoolean(sectionRaw.enabled, defaults.enabled),
    }
    // An explicitly saved section switch always wins over a migrated value.
    if (sectionKey === 'general' && 'enabled' in sectionRaw) {
      merged.enabled = toBoolean(sectionRaw.enabled, defaults.enabled)
    }
    result[sectionKey] = merged
  }

  if (!Object.hasOwn(generalRaw, 'playground')) {
    // Keep an existing per-Playground switch, but a legacy disabled chat
    // section must not hide Playground after it moved into General.
    result.general.playground = toBoolean(
      asSection(raw.chat).playground,
      SIDEBAR_MODULES_DEFAULT.general.playground
    )
  }

  const legacyChat = asSection(raw.chat)
  if (Object.hasOwn(raw, 'chat')) {
    // Keep the retired route policy through settings roundtrips without
    // exposing its removed section as a visible sidebar module.
    result.chat = {
      enabled: toBoolean(legacyChat.enabled, true),
      chat: toBoolean(legacyChat.chat, true),
    }
  }

  migrateRelocatedConsoleModules(result, raw)

  for (const [sectionKey, sectionValue] of Object.entries(raw)) {
    if (Object.hasOwn(SIDEBAR_MODULES_DEFAULT, sectionKey)) continue
    if (LEGACY_SECTIONS.has(sectionKey)) continue
    const sectionRaw = asSection(sectionValue)
    const custom: SidebarSectionConfig = {
      enabled: toBoolean(sectionRaw.enabled, true),
    }
    for (const [moduleKey, moduleValue] of Object.entries(sectionRaw)) {
      if (moduleKey === 'enabled') continue
      custom[moduleKey] = toBoolean(moduleValue, true)
    }
    result[sectionKey] = custom
  }

  for (const sectionKey of RELOCATED_CONSOLE_MODULES) {
    delete result.console[sectionKey]
  }

  return result
}

/** Read one legacy module switch that still guards a hidden direct route. */
export function readLegacySidebarModule(
  value: unknown,
  section: string,
  module: string
): boolean {
  const raw = asRecord(value)
  if (!raw) return true
  const sectionRaw = asSection(raw[section])
  return (
    toBoolean(sectionRaw.enabled, true) && toBoolean(sectionRaw[module], true)
  )
}
