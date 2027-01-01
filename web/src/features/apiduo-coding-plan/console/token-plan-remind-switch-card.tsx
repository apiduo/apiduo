import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Bell, BellOff } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Switch } from '@/components/ui/switch'

import { getUserSiteRemindPref, updateUserSiteRemindPref } from '../api'

export const TOKEN_PLAN_NOTIFY_SITE_KEY = 'tokenplan'

/**
 * Static Token Plan facade (site_key='' window subscriptions, e.g. tokenplan.apiduo.cn)
 * reminder opt-in/out toggle. Uses the virtual notification scope 'tokenplan' so
 * IsUserSiteRemindDisabled / reminder sweep honor the user's choice.
 */
export function TokenPlanRemindSwitchCard() {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const prefQuery = useQuery({
    queryKey: ['site-remind-pref', TOKEN_PLAN_NOTIFY_SITE_KEY],
    queryFn: () => getUserSiteRemindPref(TOKEN_PLAN_NOTIFY_SITE_KEY),
    staleTime: 60_000,
    meta: { errorPage: false, errorToast: false },
  })
  const enabled = prefQuery.data?.remind_enabled ?? true

  const mutation = useMutation({
    mutationFn: (next: boolean) =>
      updateUserSiteRemindPref(TOKEN_PLAN_NOTIFY_SITE_KEY, next),
    onSuccess: async (_data, next) => {
      await qc.invalidateQueries({ queryKey: ['site-remind-pref'] })
      toast.success(
        next ? t('Pool reminders enabled') : t('Pool reminders disabled')
      )
    },
    onError: () => {
      toast.error(t('Failed to update reminder preference'))
    },
  })

  return (
    <section
      className='cs-panel flex flex-wrap items-center justify-between gap-3'
      data-testid='token-plan-remind-switch-card'
    >
      <div className='flex items-center gap-2.5'>
        {enabled ? (
          <Bell
            className='text-muted-foreground size-4 shrink-0'
            aria-hidden='true'
          />
        ) : (
          <BellOff
            className='text-muted-foreground size-4 shrink-0'
            aria-hidden='true'
          />
        )}
        <div>
          <h3 className='text-sm font-semibold'>
            {t('Expiry & balance reminders')}
          </h3>
          <p className='text-muted-foreground text-xs'>{t('Notifications')}</p>
        </div>
      </div>
      <div className='flex items-center gap-2'>
        <span className='text-muted-foreground text-xs'>
          {enabled ? t('Enabled') : t('Disabled')}
        </span>
        <Switch
          checked={enabled}
          disabled={prefQuery.isLoading || mutation.isPending}
          onCheckedChange={(next) => mutation.mutate(next)}
          aria-label={t('Expiry & balance reminders')}
          data-testid='token-plan-remind-switch'
        />
      </div>
    </section>
  )
}
