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

import type { TFunction } from 'i18next'
import {
  Users,
  KeyRound,
  ChartColumn,
  Archive,
  Gauge,
  SlidersHorizontal,
  Rocket,
} from 'lucide-react'

/** 旧目录未返回分组数时才按标题识别共享包。 */
export function isTeamPackPlan(plan: {
  title: string
  coding_team_seats?: number
}): boolean {
  if (typeof plan.coding_team_seats === 'number') {
    return plan.coding_team_seats > 0
  }
  const title = plan.title.trim()
  if (!title) return false
  return /^team/i.test(title) || title.includes('共享包')
}

export function teamPackFeatures(
  plan: { coding_team_seats?: number; coding_seat_token_limit?: number },
  t: TFunction
) {
  if (typeof plan.coding_team_seats !== 'number') {
    return [
      {
        icon: Users,
        title: t('Shared by the team'),
        desc: t(
          'Team members share one quota pool and draw from it as needed.'
        ),
      },
      {
        icon: Gauge,
        title: t('Flexible usage'),
        desc: t('No fixed seats to assign, so quota is never left idle.'),
      },
      {
        icon: SlidersHorizontal,
        title: t('Centralized management'),
        desc: t(
          'One owner buys once and manages quota, tokens and usage in one place.'
        ),
      },
      {
        icon: Rocket,
        title: t('Quick onboarding'),
        desc: t(
          'Create team tokens right after purchase and connect your tools.'
        ),
      },
    ]
  }
  if (!(plan.coding_team_seats > 0)) return []
  const limit = plan.coding_seat_token_limit
  let description = t('Group keys by member, project or service.')
  if (limit === 3) {
    description = t(
      'Group keys by member, project or service—three keys per group.'
    )
  } else if (typeof limit === 'number' && limit > 0) {
    description = t(
      'Group keys by member, project or service. Keys per group: {{limit}}.',
      { limit }
    )
  }
  return [
    {
      icon: Users,
      title: t('Shared quota pool'),
      desc: t('All group keys draw from one team quota pool.'),
    },
    { icon: KeyRound, title: t('Key groups'), desc: description },
    {
      icon: ChartColumn,
      title: t('Usage by group'),
      desc: t('Track requests, tokens and quota by group, key and model.'),
    },
    {
      icon: Archive,
      title: t('One-click revoke'),
      desc: t('Archive a group to revoke all of its keys at once.'),
    },
  ]
}
