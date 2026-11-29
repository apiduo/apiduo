import { api } from '@/lib/api'

export type BatchOptionResponse = {
  success: boolean
  message?: string
  data?: { saved?: string[]; count?: number }
}

/**
 * Saves several option rows as one transaction.
 *
 * Lives in its own file rather than next to `updateSystemOption`: a settings
 * form that writes six fields through the per-key endpoint pays six round
 * trips and, worse, commits each key on its own — a rejected value in the
 * middle leaves the form half applied (new rates, old rules). The batch
 * endpoint validates the whole set first and writes it in one transaction.
 *
 * Keeping it out of `api.ts` also keeps that upstream file free of apiduo
 * lines, so a rebase never has to resolve a conflict over a helper.
 */
export async function updateSystemOptionsBatch(
  options: Record<string, string>
) {
  const res = await api.put<BatchOptionResponse>('/api/option/batch', {
    options,
  })
  return res.data
}
