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
import { MaskedValueDisplay } from '@/components/masked-value-display'

export function CodeDisplay(props: {
  code: string
  label: string
  copyTooltip: string
  copyAriaLabel: string
}) {
  const code = props.code
  const maskedCode =
    code.length <= 8
      ? '•'.repeat(code.length)
      : `${code.slice(0, 4)}${'•'.repeat(code.length - 8)}${code.slice(-4)}`
  return (
    <MaskedValueDisplay
      label={props.label}
      fullValue={code}
      maskedValue={maskedCode}
      copyTooltip={props.copyTooltip}
      copyAriaLabel={props.copyAriaLabel}
    />
  )
}
