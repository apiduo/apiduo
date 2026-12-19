import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { Alert, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'

export function PricingError(props: { cached?: boolean; onRetry: () => void }) {
  const { t } = useTranslation()
  if (!props.cached) {
    return (
      <ErrorState
        title={t('Could not load model prices.')}
        onRetry={props.onRetry}
      />
    )
  }
  return (
    <Alert className='mb-4 flex items-center justify-between gap-2'>
      <AlertTitle>{t('Refresh failed. Showing saved prices.')}</AlertTitle>
      <Button variant='outline' size='sm' onClick={props.onRetry}>
        {t('Retry')}
      </Button>
    </Alert>
  )
}
