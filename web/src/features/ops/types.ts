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
export interface OpsSeriesPoint {
  ts: number
  requests: number
  failures: number
  fail_rate: number
  p50_ms: number
  p95_ms: number
}

export interface OpsSeriesResponse {
  from: number
  to: number
  bucket: number
  points: OpsSeriesPoint[]
  note: string
}

export interface OpsBreakdownRow {
  key: string
  requests: number
  failures: number
  fail_rate: number
  p50_ms: number
  p95_ms: number
}

export interface OpsBreakdownResponse {
  dim: string
  rows: OpsBreakdownRow[]
}

export interface OpsChangeEvent {
  id: number
  kind: string
  title: string
  detail: string
  occurred_at: number
  actor: string
}

export interface OpsChangesResponse {
  events: OpsChangeEvent[]
}

export interface OpsIncident {
  id: number
  title: string
  severity: number
  status: 'open' | 'claimed' | 'resolved' | 'ignored'
  owner_id: number
  owner_name: string
  detail: string
  resolution: string
  started_at: number
  claimed_at: number
  closed_at: number
}

export interface OpsIncidentsResponse {
  items: OpsIncident[]
}

export interface OpsStatusCodeCount {
  code: string
  count: number
}

export interface OpsErrorCluster {
  fingerprint: string
  sample: string
  requests: number
  users: number
  channels: number
  first_seen: number
  last_seen: number
  /** 簇内出现的具体 HTTP 状态码；归一化会把它们合成 SERVERERROR/CLIENTERROR */
  status_codes?: OpsStatusCodeCount[]
}

export interface OpsClustersResponse {
  clusters: OpsErrorCluster[]
}

export interface OpsRateLimitSnapshot {
  channel_id: number
  limit: number
  remaining: number
  reset: string
  source: string
  updated_at: number
}

export interface OpsChannelMargin {
  channel_id: number
  revenue_usd: number
  cost_usd: number
  margin_usd: number
  margin_pct: number
  requests: number
  priced: boolean
}

export interface OpsShift {
  id: number
  owner_id: number
  owner_name: string
  started_at: number
  ended_at: number
  handover_note: string
}

export interface OpsShiftResponse {
  current: OpsShift | null
  shifts: OpsShift[]
}
