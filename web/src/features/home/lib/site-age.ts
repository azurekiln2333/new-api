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
import dayjs from '@/lib/dayjs'

export function getSiteAgeParts(startedAt: number, now: number) {
  const started = dayjs(startedAt * 1000)
  const current = dayjs(now * 1000)
  const months = current.diff(started, 'month')
  const elapsed = Math.max(
    0,
    current.diff(started.add(months, 'month'), 'second')
  )

  return [
    months,
    Math.floor(elapsed / 86400),
    Math.floor((elapsed % 86400) / 3600),
    Math.floor((elapsed % 3600) / 60),
    elapsed % 60,
  ]
}
