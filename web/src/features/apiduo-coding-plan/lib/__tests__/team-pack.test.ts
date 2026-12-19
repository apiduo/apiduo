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
import { describe, expect, it } from 'vitest'

import { isTeamPackPlan } from '../team-pack'

describe('isTeamPackPlan', () => {
  it('uses explicit group counts even when the title suggests otherwise', () => {
    expect(isTeamPackPlan({ title: 'Pro', coding_team_seats: 5 })).toBe(true)
    expect(isTeamPackPlan({ title: 'Team', coding_team_seats: 0 })).toBe(false)
  })

  it('matches titles that start with Team', () => {
    expect(isTeamPackPlan({ title: 'Team' })).toBe(true)
    expect(isTeamPackPlan({ title: 'TeamPlus' })).toBe(true)
    expect(isTeamPackPlan({ title: '  team 共享' })).toBe(true)
  })

  it('matches titles that carry the shared-pack wording', () => {
    expect(isTeamPackPlan({ title: 'Pro 共享包' })).toBe(true)
  })

  it('leaves personal tiers alone', () => {
    expect(isTeamPackPlan({ title: 'Lite' })).toBe(false)
    expect(isTeamPackPlan({ title: 'Pro 20x' })).toBe(false)
    expect(isTeamPackPlan({ title: 'Ultra' })).toBe(false)
    expect(isTeamPackPlan({ title: 'Steam' })).toBe(false)
    expect(isTeamPackPlan({ title: '   ' })).toBe(false)
  })
})
