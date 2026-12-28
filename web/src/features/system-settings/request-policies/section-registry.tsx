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
import { createSectionRegistry } from '../utils/section-registry'
import { ChannelFingerprintSection } from './channel-fingerprint-section'
import { ChannelHealthSection } from './channel-health-section'
import { CustomRulesSection } from './custom-rules-section'
import type { RequestPolicySettings } from './defaults'
import { ExternalApiSection } from './external-api-section'
import { RoutingPolicySection } from './routing-section'
import { UpstreamErrorsSection } from './upstream-errors-section'

const POLICY_SECTIONS = [
  {
    id: 'routing',
    titleKey: 'Sessions and retries',
    build: () => <RoutingPolicySection />,
  },
  {
    id: 'errors',
    titleKey: 'Upstream error responses',
    build: () => <UpstreamErrorsSection />,
  },
  {
    id: 'external-api',
    titleKey: 'External API',
    build: () => <ExternalApiSection />,
  },
  {
    id: 'custom-rules',
    titleKey: 'Custom error rules',
    build: () => <CustomRulesSection />,
  },
  {
    id: 'health',
    titleKey: 'Channel health',
    build: (settings: RequestPolicySettings) => (
      <ChannelHealthSection defaultValues={settings} />
    ),
  },
  {
    id: 'fingerprints',
    titleKey: 'Channel fingerprints',
    build: () => <ChannelFingerprintSection />,
  },
] as const

export type PolicySectionId = (typeof POLICY_SECTIONS)[number]['id']
const registry = createSectionRegistry<PolicySectionId, RequestPolicySettings>({
  sections: POLICY_SECTIONS,
  defaultSection: 'routing',
  basePath: '/system-settings/request-policies',
  urlStyle: 'path',
})
export const POLICY_SECTION_IDS = registry.sectionIds
export const getPolicySectionNavItems = registry.getSectionNavItems
export const getPolicySectionContent = registry.getSectionContent
export const getPolicySectionMeta = registry.getSectionMeta
