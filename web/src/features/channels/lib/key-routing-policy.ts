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
import { z } from 'zod'

export function isKeyRoutingPriority(value: number | null): boolean {
  return value === null || Number.isSafeInteger(value)
}

export function isKeyRoutingWeight(value: number | null): boolean {
  return (
    value === null ||
    (Number.isSafeInteger(value) && value >= 0 && value <= 1000000)
  )
}

export const keyRoutingPolicySchema = z.object({
  priority: z
    .string()
    .refine(
      (value) =>
        value === '' ||
        (/^-?\d+$/.test(value) && isKeyRoutingPriority(Number(value))),
      'Priority must be a safe integer.'
    ),
  weight: z
    .string()
    .refine(
      (value) =>
        value === '' ||
        (/^\d+$/.test(value) && isKeyRoutingWeight(Number(value))),
      'Weight must be an integer between 0 and 1000000.'
    ),
})
