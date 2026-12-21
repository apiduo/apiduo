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
import { z } from 'zod'

const integer = z
  .string()
  .trim()
  .regex(/^\d+$/)
  .refine((value) => Number.isSafeInteger(Number(value)))
const reason = z
  .string()
  .trim()
  .refine((value) => [...value].length <= 200)

export const subscriptionLookupSchema = z.object({
  subscriptionId: integer.refine((value) => Number(value) > 0),
})

export const gateRebuildSchema = z.object({
  operation_id: z
    .string()
    .trim()
    .regex(/^[A-Za-z0-9._:-]{0,64}$/),
  reason,
})

export const resolutionSchema = z.object({
  actual_quota: integer.refine((value) => Number(value) <= 2_147_483_647),
  expected_revision: integer,
  reason: reason.refine((value) => value.length > 0),
  evidence: z
    .string()
    .trim()
    .min(1)
    .refine((value) => [...value].length <= 500),
})

export type SubscriptionLookupValues = z.infer<typeof subscriptionLookupSchema>
export type GateRebuildValues = z.infer<typeof gateRebuildSchema>
export type ResolutionValues = z.infer<typeof resolutionSchema>
