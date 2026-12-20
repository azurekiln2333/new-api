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

/** Max characters the sign-up form accepts for an invitation code. */
export const MAX_INVITATION_CODE_LENGTH = 64

/** Build the shareable registration link that pre-fills an invite code. */
export function buildInvitationLink(code: string): string {
  if (typeof window === 'undefined') return ''
  return `${window.location.origin}/sign-up?invite=${encodeURIComponent(code)}`
}

/**
 * Read the invitation code carried by a registration link. `/register` and
 * `/sign-up` both keep the same search string, so one reader covers both.
 * The value is only a hint; the server validates and consumes it on submit.
 */
export function getInvitedCodeFromLocation(): string {
  if (typeof window === 'undefined') return ''
  const raw = new URLSearchParams(window.location.search).get('invite') ?? ''
  return raw.trim().slice(0, MAX_INVITATION_CODE_LENGTH)
}
