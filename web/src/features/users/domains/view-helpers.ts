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
export function domainStatusVariant(
  status: string
): 'success' | 'warning' | 'neutral' | 'danger' | 'info' {
  switch (status) {
    case 'ok':
    case 'active':
      return 'success'
    case 'warning':
    case 'expired':
      return 'warning'
    case 'exhausted':
    case 'error':
      return 'danger'
    default:
      return 'neutral'
  }
}

export function itemStatusVariant(
  status: string
): 'success' | 'warning' | 'neutral' | 'danger' | 'info' {
  switch (status) {
    case 'active':
    case 'paid':
    case 'succeeded':
    case 'completed':
    case 'success':
      return 'success'
    case 'expired':
    case 'exhausted':
    case 'cancelled':
      return 'warning'
    case 'pending':
    case 'queued':
    case 'running':
      return 'info'
    case 'failed':
    case 'revoked':
      return 'danger'
    default:
      return 'neutral'
  }
}
