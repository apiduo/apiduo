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
import type {
  CodingPlanCurrentSubscription,
  CodingPlanToken,
  CodingPlanSeat,
  CodingPlanSeatListPayload,
} from '../../types'

export function makeSubscription(
  overrides: Partial<CodingPlanCurrentSubscription> = {}
): CodingPlanCurrentSubscription {
  return {
    user_subscription_id: 9,
    plan_id: 1,
    plan_title: 'Pro',
    status: 'active',
    amount_total: 120,
    amount_used: 0,
    start_time: 1700000000,
    end_time: 1702592000,
    coding_protocols: ['/v1/messages', '/v1/responses'],
    coding_model_prefixes: ['claude-sonnet-*'],
    coding_window_5h_quota: 12,
    coding_window_week_quota: 45,
    coding_window_short_seconds: 18000,
    coding_window_long_seconds: 604800,
    coding_concurrency_limit: 4,
    coding_token_limit: 4,
    coding_rpm_limit: 0,
    coding_version: 'v1',
    window_5h_used: 0,
    window_week_used: 0,
    concurrency_active: 0,
    rpm_used: 0,
    reset_total: 0,
    reset_used: 0,
    reset_remaining: 0,
    last_reset_at: 0,
    ...overrides,
  }
}

export function makeToken(
  overrides: Partial<CodingPlanToken> = {}
): CodingPlanToken {
  return {
    id: 7,
    user_subscription_id: 9,
    name: 'Laptop',
    token_prefix: 'sk-coding-abcdef',
    protocols: ['/v1/messages'],
    status: 'active',
    expires_at: 0,
    revoked_at: 0,
    last_used_at: 0,
    created_at: 1700000000,
    updated_at: 1700000000,
    ...overrides,
  }
}

export function makeSeat(
  overrides: Partial<CodingPlanSeat> = {}
): CodingPlanSeat {
  const { used_quota = 4500000, reserved_quota = 0 } = overrides
  return {
    usage_available: true,
    id: 11,
    user_subscription_id: 9,
    name: 'Frontend',
    kind: 'project',
    status: 'active',
    budget_mode: 'soft',
    budget_quota: 5000000,
    concurrency_limit: 0,
    effective_concurrency_limit: 0,
    active_concurrency: 0,
    concurrency_available: true,
    note: '',
    version: 3,
    created_at: 1700000000,
    updated_at: 1700000000,
    archived_at: 0,
    token_count: 1,
    active_token_count: 1,
    used_quota,
    reserved_quota,
    occupied_quota: used_quota + reserved_quota,
    last_used_at: 1700000010,
    ...overrides,
  }
}
export function seatList(
  seats: CodingPlanSeat[] = [makeSeat()]
): CodingPlanSeatListPayload {
  return {
    subscription_id: 9,
    plan_title: 'Studio',
    usage_available: true,
    team_enabled: true,
    coding_team_seats: 4,
    coding_seat_token_limit: 3,
    coding_seat_concurrency_limit: 0,
    concurrency_available: true,
    coding_token_limit: 12,
    used_seat_slots: seats.filter((seat) => seat.status !== 'archived').length,
    seats,
  }
}
export const teamSubscription = makeSubscription({
  plan_title: 'Studio',
  coding_team_seats: 4,
  coding_seat_token_limit: 3,
  coding_token_limit: 12,
})
