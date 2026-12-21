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
  CodingPlanInviteConfig,
  CodingPlanInviteReward,
  CodingPlanInviteSelf,
} from '../../types'

export const inviteConfig: CodingPlanInviteConfig = {
  hold_days: 14,
  activation_window_days: 7,
  coupon_valid_days: 75,
  credit_valid_days: 180,
  cap_fen_per_order: 3000,
  rate_bp_by_plan: { 1: 1000 },
  cap_fen_by_plan: {},
  coupon_face_fen_by_plan: { 1: 800 },
  coupon_eligible_plan_ids: [1],
  inviter_30d_max_grants: 3,
  inviter_30d_max_face_fen: 2400,
  providers: ['alipay', 'wxpay', 'epay'],
}

export const inviteSelf: CodingPlanInviteSelf = {
  enabled: true,
  shadow: false,
  asset: 'coding_quota',
  code: 'TOKEN123',
  linked: false,
  inviter: null,
  candidate: null,
  eligible_to_invite: true,
  eligible_to_be_invited: true,
  ineligible_reason: '',
  stats: { confirmed: 0, pending: 0, available: 0, applied: 0 },
  rewards: [],
  config: inviteConfig,
}

export const inviteReward: CodingPlanInviteReward = {
  id: 1,
  asset: 'coding_quota',
  party: 'inviter',
  kind: 'grant',
  status: 'vested',
  face_fen: 800,
  quota: 4000000,
  expires_at: 0,
  created_at: 1700000000,
  applied_at: 0,
  reason: '',
  plan_id: 1,
}
