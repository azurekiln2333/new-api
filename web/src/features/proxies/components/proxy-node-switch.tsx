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
import { useTranslation } from 'react-i18next'

import { Spinner } from '@/components/ui/spinner'
import { Switch } from '@/components/ui/switch'

import { useNodeRowActions } from '../hooks/use-node-row-actions'
import type { ProxyNode } from '../types'

/** Turns a subscription node or group on and off. It stays where it is while
 * the change is saved, and only moves once the server confirmed it. */
export function ProxyNodeSwitch(props: { node: ProxyNode }) {
  const { t } = useTranslation()
  const { engineConfigured, switches } = useNodeRowActions()
  const node = props.node
  const saving = switches.saving.has(node.id)
  return (
    <span className='relative inline-flex items-center'>
      {saving && (
        <Spinner className='absolute -start-5 size-3.5' aria-hidden='true' />
      )}
      <Switch
        size='sm'
        checked={node.enabled}
        readOnly={saving}
        aria-busy={saving}
        disabled={!node.enabled && !(engineConfigured && node.supported)}
        aria-label={t(node.enabled ? 'Disable {{name}}' : 'Enable {{name}}', {
          name: node.name,
        })}
        onCheckedChange={() => void switches.toggle(node)}
      />
    </span>
  )
}
