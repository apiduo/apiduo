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
// APIDUO:plaza-prefetch:BEGIN
import { lazy, Suspense } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'

// A failed animation chunk must still leave the user a working retry button.
const ErrorState = lazy<typeof PricingAlert>(() =>
  import('@/components/error-state')
    .then((module) => ({ default: module.ErrorState }))
    .catch(() => ({ default: PricingAlert }))
)

export function PricingError(props: { cached?: boolean; onRetry: () => void }) {
  const { t } = useTranslation()
  const title = props.cached
    ? t('Refresh failed. Showing saved prices.')
    : t('Could not load model prices.')
  const alert = <PricingAlert title={title} onRetry={props.onRetry} />
  if (props.cached) return alert
  return (
    <Suspense fallback={alert}>
      <ErrorState title={title} onRetry={props.onRetry} />
    </Suspense>
  )
}

function PricingAlert(props: { title: string; onRetry: () => void }) {
  const { t } = useTranslation()
  return (
    <Alert className='mb-4 flex items-center justify-between gap-2'>
      <AlertTitle>{props.title}</AlertTitle>
      <Button variant='outline' size='sm' onClick={props.onRetry}>
        {t('Retry')}
      </Button>
    </Alert>
  )
}
// APIDUO:plaza-prefetch:END
