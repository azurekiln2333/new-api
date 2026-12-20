import type { CNBOrganization } from './cnb-types'

export type CNBStatusVariant = 'success' | 'warning' | 'danger' | 'neutral'

/** Maps the CNB organization projection onto a badge label and variant. */
export function cnbStatusPresentation(
  status: CNBOrganization['status'],
  enabled: boolean,
  conflict = false
): { label: string; variant: CNBStatusVariant } {
  if (conflict) return { label: 'Conflict', variant: 'warning' }
  if (!enabled) return { label: 'Offline', variant: 'danger' }
  switch (status) {
    case 'online':
      return { label: 'Online', variant: 'success' }
    case 'cooldown':
      return { label: 'Cooldown', variant: 'warning' }
    case 'offline':
      return { label: 'Offline', variant: 'danger' }
    case 'unknown':
      return { label: 'Unknown', variant: 'neutral' }
  }
}
