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

/** Where an instance found its public address, and what to do when it did not. */
export const IP_SOURCE_TEXT: Record<string, string> = {
  env: 'Set by INSTANCE_PUBLIC_IP',
  trace: 'Detected through the public IPv4 discovery URL',
  unavailable:
    'Not detected: set INSTANCE_PUBLIC_IP or check the public IPv4 discovery URL',
  invalid_override: 'INSTANCE_PUBLIC_IP is not a public IPv4 address',
}
