import { useQueryClient } from '@tanstack/react-query'
import { RotateCcw, Save } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  BUILTIN_PLAZA_BANNER,
  isValidPlazaBannerUrl,
  resolvePlazaBannerUrls,
} from '@/features/pricing/lib/plaza-banner'
import { cn } from '@/lib/utils'

import { useUpdateOptionsBatch } from '../hooks/use-update-options-batch'
import { PlazaScenesEditor } from './plaza-scenes-editor'
import {
  PLAZA_SCENES_OPTION_KEY,
  usePlazaScenesDraft,
} from './use-plaza-scenes-draft'

export type PlazaSettingsSectionProps = {
  scenes: string
  bannerLight: string
  bannerDark: string
}

const LIGHT_OPTION_KEY = 'console_setting.plaza_banner_light'
const DARK_OPTION_KEY = 'console_setting.plaza_banner_dark'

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

  useEffect(() => {
    setFailed(false)
  }, [props.image])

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
  const [banner, setBanner] = useState(initialBanner)
  const [bannerBaseline, setBannerBaseline] = useState(initialBanner)

  useEffect(() => {
    setBanner(initialBanner)
    setBannerBaseline(initialBanner)
  }, [initialBanner])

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
  const dirty = bannerDirty || draft.dirty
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

  const handleSave = async () => {
    if (!dirty || blocked) return
    const options: Record<string, string> = {}
    if (trimmed.light !== bannerBaseline.light.trim()) {
      options[LIGHT_OPTION_KEY] = trimmed.light
    }
    if (trimmed.dark !== bannerBaseline.dark.trim()) {
      options[DARK_OPTION_KEY] = trimmed.dark
    }
    let preparedScenes: ReturnType<typeof draft.prepareSave> | null = null
    if (draft.dirty) {
      preparedScenes = draft.prepareSave((key) => t(key))
      options[PLAZA_SCENES_OPTION_KEY] = preparedScenes.value
    }
    if (Object.keys(options).length === 0) return
    await updateOptions.mutateAsync({ options })
    setBanner(trimmed)
    setBannerBaseline(trimmed)
    if (preparedScenes) {
      draft.commitSaved(preparedScenes.rows, preparedScenes.value)
    }
    // The public plaza reads both settings from /api/models; refresh it so
    // opening the plaza in this tab immediately shows the new configuration.
    void queryClient.invalidateQueries({ queryKey: ['model-catalog'] })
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
            disabled={!canResetBanner || updateOptions.isPending}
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
                  ...current,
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
                  ...current,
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
            image={previewUrls.light}
            theme='light'
            label={t('Light')}
          />
          <BannerPreview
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

      <div className='flex flex-wrap items-center gap-2 border-t pt-4'>
        <Button
          type='button'
          size='sm'
          onClick={handleSave}
          disabled={!dirty || blocked || updateOptions.isPending}
        >
          <Save className='mr-1.5 size-3.5' />
          {updateOptions.isPending ? t('Saving...') : t('Save Changes')}
        </Button>
        {dirty && (
          <span className='text-muted-foreground text-xs'>
            {t('Unsaved changes')}
          </span>
        )}
      </div>
    </div>
  )
}
