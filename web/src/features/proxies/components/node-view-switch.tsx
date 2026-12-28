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

import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import {
  SEGMENTED_SWITCH_CLASS,
  SEGMENTED_SWITCH_ITEM_CLASS,
} from '@/features/task-plugins/components/plugin-kind-switch'

export type NodeView = 'nodes' | 'groups'

/** Shows the subscriptions as single nodes or as their proxy groups. */
export function NodeViewSwitch(props: {
  value: NodeView
  onValueChange: (view: NodeView) => void
}) {
  const { t } = useTranslation()
  return (
    <ToggleGroup
      value={[props.value]}
      onValueChange={(value) => {
        const next = value.find((view) => view !== props.value)
        if (next) props.onValueChange(next as NodeView)
      }}
      aria-label={t('View')}
      spacing={1}
      className={SEGMENTED_SWITCH_CLASS}
    >
      <ToggleGroupItem value='nodes' className={SEGMENTED_SWITCH_ITEM_CLASS}>
        {t('Nodes')}
      </ToggleGroupItem>
      <ToggleGroupItem value='groups' className={SEGMENTED_SWITCH_ITEM_CLASS}>
        {t('Groups')}
      </ToggleGroupItem>
    </ToggleGroup>
  )
}
