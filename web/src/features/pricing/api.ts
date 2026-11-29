import { api } from '@/lib/api'

// APIDUO:plaza:BEGIN
import type {
  ModelCatalogResponse,
  ModelUsageResponse,
  PricingData,
} from './types'
// APIDUO:plaza:END

// ----------------------------------------------------------------------------
// Pricing APIs
// ----------------------------------------------------------------------------

// Get model pricing data
export async function getPricing(): Promise<PricingData> {
  const res = await api.get('/api/pricing')
  return res.data
}

// APIDUO:plaza:BEGIN
// Get the sellable model catalog: description, tags, context window, modalities
// and capabilities. Pricing owns the money; this owns the selection fields.
export async function getModelCatalog(): Promise<ModelCatalogResponse> {
  const res = await api.get('/api/models')
  return res.data
}

/**
 * Per-model traffic for the "most used" ordering. A separate call because the
 * gateway aggregates it from the log store; the plaza renders prices first and
 * fills popularity in when it arrives (or never, on an empty deployment).
 */
export async function getModelUsage(): Promise<ModelUsageResponse> {
  const res = await api.get('/api/models-usage')
  return res.data
}
// APIDUO:plaza:END
