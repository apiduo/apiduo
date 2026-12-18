import type { QueryClient } from '@tanstack/react-query'
import i18next from 'i18next'
import { toast } from 'sonner'

import { handleServerError } from '@/lib/handle-server-error'

import { deleteVendor as deleteVendorAPI } from '../api'
// APIDUO:plaza-catalog:BEGIN
import { invalidateVendorData } from '../vendor-api'
// APIDUO:plaza-catalog:END

// ============================================================================
// Vendor Actions
// ============================================================================

/**
 * Delete a vendor
 */
export async function handleDeleteVendor(
  id: number,
  queryClient?: QueryClient,
  onSuccess?: () => void
): Promise<void> {
  try {
    const response = await deleteVendorAPI(id)
    if (response.success) {
      toast.success(i18next.t('Vendor deleted successfully'))
      // APIDUO:plaza-catalog:BEGIN
      if (queryClient) await invalidateVendorData(queryClient)
      // APIDUO:plaza-catalog:END
      onSuccess?.()
    } else {
      handleServerError(response, i18next.t('Failed to delete vendor'))
    }
  } catch (error: unknown) {
    handleServerError(error, i18next.t('Failed to delete vendor'))
  }
}
