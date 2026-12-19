import type { TFunction } from 'i18next'

export function groupName(
  group: { seat_id?: number; seat_name?: string; seat_kind?: string },
  t: TFunction
) {
  if (
    group.seat_kind === 'legacy' ||
    group.seat_name === 'Legacy shared keys'
  ) {
    return t('Legacy shared keys')
  }
  if (!group.seat_id) return '—'
  return group.seat_name || `#${group.seat_id}`
}

export function tokenStatusLabelKey(status: string): string {
  switch (status) {
    case 'active':
      return 'Active'
    case 'suspended':
      return 'Suspended'
    case 'archived':
      return 'Archived'
    case 'revoked':
      return 'Revoked'
    case 'expired':
      return 'Expired'
    default:
      return status
  }
}
