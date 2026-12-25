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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { RotateCcw, Save } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  BUILTIN_PLAZA_BANNER,
  isValidPlazaBannerUrl,
  resolvePlazaBannerUrls,
} from '@/features/pricing/lib/plaza-banner'
import { api } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'
import { createServerError } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { SettingsSwitchField } from '../components/settings-form-layout'
import { useUpdateOptionsBatch } from '../hooks/use-update-options-batch'
import { ModelLifecycleSettingsCard } from './model-lifecycle-settings-card'
import { PlazaScenesEditor } from './plaza-scenes-editor'
import { usePlazaScenesDraft } from './use-plaza-scenes-draft'

export type PlazaSettingsSectionProps = {
  scenes: string
  bannerLight: string
  bannerDark: string
  hideOfferDisplay?: boolean
}

const LIGHT_OPTION_KEY = 'console_setting.plaza_banner_light'
const DARK_OPTION_KEY = 'console_setting.plaza_banner_dark'
const HIDE_OFFER_DISPLAY_KEY = 'console_setting.plaza_hide_offer_display'

const URL_ERROR_KEY = 'Enter an http(s) image URL, or leave empty.'

type PreviewTheme = 'light' | 'dark'

/**
 * Small mirror of the public hero so an operator can judge an image before
 * saving. Light and dark are rendered with fixed swatches on purpose: the
 * console may itself be in the opposite theme, and the preview's job is to
 * show both targets at once.
 */
function BannerPreview(props: {
  image?: string
  theme: PreviewTheme
  label: string
}) {
  const { t } = useTranslation()
  const [failed, setFailed] = useState(false)

  const isDark = props.theme === 'dark'
  const showImage = Boolean(props.image) && !failed

  return (
    <figure className='min-w-0 space-y-2'>
      <figcaption className='text-muted-foreground text-xs font-medium'>
        {props.label}
      </figcaption>
      <div
        className={cn(
          'relative isolate h-28 overflow-hidden rounded-lg border',
          isDark
            ? 'border-white/15 bg-[#2b2b2b] text-zinc-50'
            : 'border-black/10 bg-white text-zinc-900'
        )}
      >
        {showImage ? (
          <>
            <img
              src={props.image}
              alt=''
              aria-hidden='true'
              className='absolute inset-0 -z-20 size-full object-cover'
              onError={() => setFailed(true)}
            />
            <div
              aria-hidden='true'
              className={cn(
                'absolute inset-0 -z-10 bg-gradient-to-r',
                isDark
                  ? 'from-[#2b2b2b] via-[#2b2b2b]/85 to-[#2b2b2b]/55'
                  : 'from-white via-white/85 to-white/55'
              )}
            />
          </>
        ) : (
          <div
            aria-hidden='true'
            className='absolute inset-0 -z-20'
            style={{
              background: isDark
                ? 'radial-gradient(ellipse 52% 130% at 92% -30%, rgba(106,152,255,0.28), transparent 68%)'
                : 'radial-gradient(ellipse 52% 130% at 92% -30%, rgba(59,130,246,0.18), transparent 68%)',
            }}
          />
        )}
        <div className='relative flex h-full flex-col justify-center gap-1.5 px-3'>
          <span className='text-[10px] font-medium tracking-[0.12em] uppercase opacity-65'>
            {t('Model catalog · pricing · contracts')}
          </span>
          <span className='text-base leading-none font-semibold tracking-tight'>
            {t('Model Square')}
          </span>
          <span
            className={cn(
              'mt-1 block h-5 w-full max-w-[13rem] rounded-md border px-2 text-[10px] leading-5',
              isDark
                ? 'border-white/15 bg-white/5 text-white/55'
                : 'border-black/10 bg-white text-black/45'
            )}
          >
            {t('Search models...')}
          </span>
        </div>
      </div>
    </figure>
  )
}

/**
 * Single operator page for the model plaza: top banner artwork and the scene
 * shortcut chips. Both live on the same `console_setting` row family and are
 * edited together, so they share one save action and one dirty state instead
 * of splitting the sidebar into two near-identical entries.
 */
export function PlazaSettingsSection(props: PlazaSettingsSectionProps) {
  const { t } = useTranslation()
  const updateOptions = useUpdateOptionsBatch()
  const queryClient = useQueryClient()

  const initialBanner = useMemo(
    () => ({
      light: props.bannerLight ?? '',
      dark: props.bannerDark ?? '',
    }),
    [props.bannerLight, props.bannerDark]
  )
  const [bannerDraft, setBanner] = useState<typeof initialBanner | null>(null)
  const [bannerBaseline, setBannerBaseline] = useState(initialBanner)
  const banner = bannerDraft ?? bannerBaseline
  const [previousBanner, setPreviousBanner] = useState(initialBanner)
  if (previousBanner !== initialBanner) {
    setPreviousBanner(initialBanner)
    setBannerBaseline(initialBanner)
  }

  // 优惠展示开关与 banner 一样跟随 props 同步：保存成功后 system-options 刷新
  // 会带来新的基线，脏状态随之清掉；未保存的改动不会被覆盖。
  const initialHideOfferDisplay = props.hideOfferDisplay === true
  const [hideOfferDisplay, setHideOfferDisplay] = useState(
    initialHideOfferDisplay
  )
  const [previousHideOfferDisplay, setPreviousHideOfferDisplay] = useState(
    initialHideOfferDisplay
  )
  if (previousHideOfferDisplay !== initialHideOfferDisplay) {
    setPreviousHideOfferDisplay(initialHideOfferDisplay)
    setHideOfferDisplay(initialHideOfferDisplay)
  }

  const draft = usePlazaScenesDraft(props.scenes)

  const trimmed = {
    light: banner.light.trim(),
    dark: banner.dark.trim(),
  }
  const lightInvalid = !isValidPlazaBannerUrl(trimmed.light)
  const darkInvalid = !isValidPlazaBannerUrl(trimmed.dark)
  const bannerInvalid = lightInvalid || darkInvalid
  const bannerDirty =
    trimmed.light !== bannerBaseline.light.trim() ||
    trimmed.dark !== bannerBaseline.dark.trim()
  const offerDisplayDirty = hideOfferDisplay !== initialHideOfferDisplay
  const dirty = bannerDirty || offerDisplayDirty || draft.dirty
  const blocked = bannerInvalid || draft.errors.length > 0
  // 只要还填着自定义地址就能一键回到内置图；两项已经为空就没什么可恢复的。
  const canResetBanner = trimmed.light !== '' || trimmed.dark !== ''

  const previewUrls = resolvePlazaBannerUrls(
    {
      light: lightInvalid ? '' : trimmed.light,
      dark: darkInvalid ? '' : trimmed.dark,
    },
    BUILTIN_PLAZA_BANNER
  )

  const replaceScenes = useMutation({
    mutationFn: async (value: string) => {
      const { data } = await api.put<{ success: boolean; message?: string }>(
        '/api/models/scenes',
        JSON.parse(value)
      )
      if (!data?.success) {
        throw createServerError(data, t('Failed to update setting'))
      }
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ['system-options'] })
      void queryClient.invalidateQueries({ queryKey: ['model-catalog'] })
      void queryClient.invalidateQueries({ queryKey: ['pricing'] })
    },
    onError: (error) => handleServerError(error, t('Failed to update setting')),
  })
  const saving = updateOptions.isPending || replaceScenes.isPending
  const handleSave = async () => {
    if (!dirty || blocked || saving) return
    const options: Record<string, string | boolean> = {}
    if (trimmed.light !== bannerBaseline.light.trim()) {
      options[LIGHT_OPTION_KEY] = trimmed.light
    }
    if (trimmed.dark !== bannerBaseline.dark.trim()) {
      options[DARK_OPTION_KEY] = trimmed.dark
    }
    if (offerDisplayDirty) {
      options[HIDE_OFFER_DISPLAY_KEY] = hideOfferDisplay
    }
    try {
      if (draft.dirty) {
        const prepared = draft.prepareSave((key) => t(key))
        await replaceScenes.mutateAsync(prepared.value)
        draft.commitSaved(prepared)
        if (!bannerDirty && !offerDisplayDirty) {
          toast.success(t('Setting updated successfully'))
        }
      }
      if (bannerDirty || offerDisplayDirty) {
        await updateOptions.mutateAsync({ options })
        if (bannerDirty) {
          setBanner((current) => (current === bannerDraft ? null : current))
          setBannerBaseline(trimmed)
        }
        void queryClient.invalidateQueries({ queryKey: ['model-catalog'] })
        // 开关同时随定价快照下发（目录失败时的回退），两份缓存一起失效。
        void queryClient.invalidateQueries({ queryKey: ['pricing'] })
      }
    } catch {
      // Each mutation reports its own failure and leaves unsaved changes available for retry.
    }
  }

  const handleResetBanner = () => {
    setBanner({ light: '', dark: '' })
  }

  return (
    <div className='flex flex-col gap-8'>
      <section className='flex flex-col gap-4'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h3 className='text-base font-semibold'>{t('Top banner')}</h3>
          <Button
            type='button'
            size='sm'
            variant='outline'
            onClick={handleResetBanner}
            disabled={!canResetBanner || saving}
          >
            <RotateCcw className='mr-1.5 size-3.5' />
            {t('Restore defaults')}
          </Button>
        </div>
        <p className='text-muted-foreground max-w-prose text-sm'>
          {t(
            'Optional background images for the banner at the top of the model plaza. Leave both empty to use the built-in aurora background; if the dark image is empty it reuses the light image.'
          )}
        </p>

        <div className='grid gap-4 md:grid-cols-2'>
          <div className='space-y-2'>
            <Label htmlFor='plaza-banner-light'>
              {t('Light background image URL')}
            </Label>
            <Input
              id='plaza-banner-light'
              value={banner.light}
              onChange={(event) =>
                setBanner((current) => ({
                  ...(current ?? bannerBaseline),
                  light: event.target.value,
                }))
              }
              placeholder='https://example.com/banner-light.webp'
              aria-invalid={lightInvalid}
              spellCheck={false}
            />
            {lightInvalid && (
              <p className='text-destructive text-xs'>{t(URL_ERROR_KEY)}</p>
            )}
          </div>
          <div className='space-y-2'>
            <Label htmlFor='plaza-banner-dark'>
              {t('Dark background image URL')}
            </Label>
            <Input
              id='plaza-banner-dark'
              value={banner.dark}
              onChange={(event) =>
                setBanner((current) => ({
                  ...(current ?? bannerBaseline),
                  dark: event.target.value,
                }))
              }
              placeholder={t('Leave empty to reuse the light image')}
              aria-invalid={darkInvalid}
              spellCheck={false}
            />
            {darkInvalid && (
              <p className='text-destructive text-xs'>{t(URL_ERROR_KEY)}</p>
            )}
          </div>
        </div>

        <div className='grid gap-4 sm:grid-cols-2'>
          <BannerPreview
            key={`light-${previewUrls.light}`}
            image={previewUrls.light}
            theme='light'
            label={t('Light')}
          />
          <BannerPreview
            key={`dark-${previewUrls.dark}`}
            image={previewUrls.dark}
            theme='dark'
            label={t('Dark')}
          />
        </div>

        <div className='space-y-1'>
          <p className='text-muted-foreground text-xs'>
            {t('Recommended 1600×480 or wider, landscape.')}
          </p>
          <p className='text-muted-foreground text-xs'>
            {t(
              'The banner overlays a theme-coloured scrim so the title, stats and search stay legible.'
            )}
          </p>
          <p className='text-muted-foreground text-xs'>
            {t(
              'The right side has a subtle CSS light motion that turns off when reduced motion is preferred.'
            )}
          </p>
        </div>
      </section>

      <section className='border-border flex flex-col gap-4 border-t pt-8'>
        <h3 className='text-base font-semibold'>{t('Scenes')}</h3>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Scenes are the shortcut filters above the price list. Built-in scenes can be renamed or hidden; a custom scene matches every condition below.'
          )}
        </p>
        <PlazaScenesEditor draft={draft} />
        {draft.errors.length > 0 && (
          <ul className='text-destructive space-y-0.5 text-xs'>
            {draft.errors.map((error, index) => (
              <li
                // oxlint-disable-next-line react/no-array-index-key -- 提示是一次性渲染的，没有稳定标识。
                key={index}
              >
                · {t(error.key, error.params)}
              </li>
            ))}
          </ul>
        )}
      </section>

      <section className='border-border flex flex-col gap-4 border-t pt-8'>
        <h3 className='text-base font-semibold'>{t('Offer display')}</h3>
        <SettingsSwitchField
          controlId='plaza-hide-offer-display'
          checked={hideOfferDisplay}
          onCheckedChange={setHideOfferDisplay}
          label={t('Hide offer display')}
          description={t(
            'Hide offer tickets and struck-through base prices on cards, rows and details, e.g. 80% off or +60% | 1.6×.'
          )}
        />
      </section>

      <div className='flex flex-wrap items-center gap-2 border-t pt-4'>
        <Button
          type='button'
          size='sm'
          onClick={handleSave}
          disabled={!dirty || blocked || saving}
        >
          <Save className='mr-1.5 size-3.5' />
          {saving ? t('Saving...') : t('Save Changes')}
        </Button>
        {dirty && (
          <span className='text-muted-foreground text-xs'>
            {t('Unsaved changes')}
          </span>
        )}
      </div>
      <ModelLifecycleSettingsCard />
    </div>
  )
}
