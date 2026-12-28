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
 * Trace detail read, kept out of the shared api.ts.
 *
 * Reasons this is its own module:
 *   1. api.ts is an upstream file; every line added there is merge debt. The
 *      trace feature can own a new file instead.
 *   2. The shape below is a whitelist mirrored from pkg/apiduo/trace/fetch.go,
 *      not the Langfuse payload. Keeping both sides in one small file makes a
 *      mismatch obvious during review.
 *   3. The read is split into two calls: metadata (a fraction of a KB, drawn
 *      immediately) and the request/response body (up to several MB in
 *      body_mode=full, fetched separately so a slow body never blocks the
 *      metrics or turns into a timeout for the whole drawer).
 */
import { api } from '@/lib/api'

export interface TraceObservation {
  /** Langfuse "t-…" span id; drives the peek deep link. */
  observation_id: string
  trace_id: string
  name: string
  type: string
  level: string
  status_message: string
  start_time: string
  end_time: string
  latency_s: number
  ttft_s: number
  model: string
  input: string
  output: string
  prompt_tokens: number
  completion_tokens: number
  environment: string
  release: string
  content_sampled: boolean
  /**
   * Tri-state counterpart of content_sampled: "sampled" / "stripped" when the
   * span carries the flag, "unknown" on spans written before the flag existed.
   * Optional so an older backend stays readable.
   */
  content_flag?: 'sampled' | 'stripped' | 'unknown'
  request_id: string
  channel_id: string
  group: string
  token_name: string
  format: string
}

/**
 * `reason` separates the two normal empty states from a real failure:
 * "disabled" (tracing is off) and "not_found" (sampled out, or aged out of
 * retention). Both render as an explanation, never as an error toast.
 */
export interface TraceDetailResult {
  observation: TraceObservation | null
  reason?: 'disabled' | 'not_found'
}

async function getTracePath(
  traceId: string,
  suffix: '' | '/meta' | '/io',
  requestId?: string
): Promise<TraceDetailResult> {
  const query = requestId ? `?request_id=${encodeURIComponent(requestId)}` : ''
  const res = await api.get<{
    success: boolean
    data?: TraceObservation | null
    reason?: 'disabled' | 'not_found'
  }>(
    `/api/apiduo/trace/detail/${encodeURIComponent(traceId)}${suffix}${query}`,
    {
      // The component dedupes by full scope (session + target + trace +
      // request). The shared axios layer dedupes by URL only, which could hand
      // back an in-flight response from a previous session or export target.
      disableDuplicate: true,
    }
  )
  return { observation: res.data?.data ?? null, reason: res.data?.reason }
}

/**
 * Legacy single-call read (full observation). Kept so a new frontend can fall
 * back to it when an older backend answers 404 for /meta and /io during a
 * rolling deploy or a rollback.
 */
export function getTraceDetail(
  traceId: string,
  requestId?: string
): Promise<TraceDetailResult> {
  return getTracePath(traceId, '', requestId)
}

/** Metadata without prompt/response: small, fast, enough to draw the metrics. */
export function getTraceMeta(
  traceId: string,
  requestId?: string
): Promise<TraceDetailResult> {
  return getTracePath(traceId, '/meta', requestId)
}

/**
 * Request/response body only. Can take seconds (and several MB) in full mode;
 * callers render it when it arrives instead of holding the drawer on it.
 */
export function getTraceIO(
  traceId: string,
  requestId?: string
): Promise<TraceDetailResult> {
  return getTracePath(traceId, '/io', requestId)
}
