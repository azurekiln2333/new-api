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

/**
 * Shared wording for where an instance's public IPv4 came from. The system
 * instances table and the Cloudflare DNS settings both explain the same four
 * sources, so they read this single map instead of keeping two copies.
 *
 * Keys match `info.host.ip_source`; values are translation keys. Only the
 * problem states carry an explanation — a working `env` or `trace` source is
 * self-describing next to the badge.
 */
export const IP_SOURCE_TEXT: Record<string, string> = {
  env: 'From INSTANCE_PUBLIC_IP',
  trace: 'From the discovery URL',
  unavailable:
    'No public IPv4 was discovered. Set INSTANCE_PUBLIC_IP on the instance, or fill the discovery URL.',
  invalid_override:
    'INSTANCE_PUBLIC_IP is set but is not a valid IPv4 address. Fix that environment variable and restart the instance.',
}
