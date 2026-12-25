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
import { useQueryClient } from '@tanstack/react-query'
import { Check } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  APPEARANCE_PRESETS,
  APIDUO_SITE_TEMPLATES,
  matchPreset,
  presetToAppearance,
  type ApiduoAppearance,
  type ApiduoEffectStyle,
  type ApiduoLoginDomainRule,
  type ApiduoSiteTemplateId,
} from '@/features/apiduo-appearance'
import { APIDUO_HOLIDAYS } from '@/features/apiduo-appearance/holidays'
import { cn } from '@/lib/utils'

import {
  SettingsFormGrid,
  SettingsFormGridItem,
  SettingsSwitchField,
} from '../components/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '../components/settings-section'
import { useUpdateOptionsBatch } from '../hooks/use-update-options-batch'
import type { SiteSettings } from '../types'

const SPEED_MIN = 600
const SPEED_MAX = 12000
const RING_MIN = 0.5
const RING_MAX = 4
const TAIL_MIN = 30
const TAIL_MAX = 300

/** Swatches are mid-luminance so the highlight stays legible on both themes. */
/** Readable names for the effect styles: the enum value never reaches the UI. */
const STYLE_LABELS: Record<ApiduoEffectStyle, string> = {
  flow: 'Flowing',
  rainbow: 'Rainbow',
  spotlight: 'Spotlight',
  sheen: 'Sheen',
  pulse: 'Pulse',
  none: 'None',
}

/** Swatch previews for the site-wide templates: [light, dark] canvases. */
const SITE_TEMPLATE_PREVIEW: Record<
  ApiduoSiteTemplateId,
  { labelKey: string; hintKey: string; swatch: string; accent: string }
> = {
  classic: {
    labelKey: 'Classic',
    hintKey: 'Upstream look. Each user keeps their own colour preset.',
    swatch: 'linear-gradient(135deg,#f8fafc 0%,#e2e8f0 55%,#cbd5e1 100%)',
    accent: '#2f5cf6',
  },
  neon: {
    labelKey: 'Neon Cyber',
    hintKey:
      'Dark canvas, cyan-pink neon glow, scanlines and perspective grid.',
    swatch:
      'radial-gradient(120% 100% at 85% 0%,#22d3ee 0%,#0c3a4a 35%,#05060c 72%), radial-gradient(90% 80% at 10% 100%,#ff2d95 0%,transparent 55%)',
    accent: '#22d3ee',
  },
  glass: {
    labelKey: 'Glassmorphism',
    hintKey: 'Frosted translucent cards floating on a soft colour field.',
    swatch:
      'radial-gradient(70% 70% at 80% 10%,#a5b4fc 0%,transparent 65%), radial-gradient(70% 70% at 15% 85%,#f9a8d4 0%,transparent 60%), linear-gradient(135deg,#eef2ff,#e0f2fe)',
    accent: '#6366f1',
  },
  swiss: {
    labelKey: 'Swiss Minimal',
    hintKey: 'Generous whitespace, strict grid, ink and one red accent.',
    swatch:
      'repeating-linear-gradient(0deg,#e4e4e7 0 1px,transparent 1px 14px), repeating-linear-gradient(90deg,#e4e4e7 0 1px,transparent 1px 14px), #fafafa',
    accent: '#111113',
  },
  'tech-aurora': {
    labelKey: 'Tech Aurora',
    hintKey: 'Deep-space dark canvas with violet and cyan aurora light.',
    swatch:
      'radial-gradient(120% 90% at 85% 0%,#5b3fd9 0%,#241a66 38%,#06070d 78%), linear-gradient(135deg,#06070d,#0a3a4a)',
    accent: '#7c5cff',
  },
  hud: {
    labelKey: 'Hologram HUD',
    hintKey: 'Deep-space HUD panels with cyan-amber instrumentation marks.',
    swatch:
      'radial-gradient(110% 90% at 20% 0%,#0ea5e9 0%,#071b2e 42%,#030a12 75%), linear-gradient(135deg,#030a12,#3b2a08)',
    accent: '#38bdf8',
  },
  terminal: {
    labelKey: 'Terminal',
    hintKey: 'Green-screen monospace, prompt framing and log-stream panels.',
    swatch:
      'radial-gradient(110% 90% at 80% 0%,#22c55e 0%,#0a2a18 38%,#050806 75%), repeating-linear-gradient(0deg,rgba(34,197,94,.14) 0 1px,transparent 1px 6px)',
    accent: '#22c55e',
  },
  bento: {
    labelKey: 'Bento Grid',
    hintKey: 'Bright tiled cards with vivid multi-colour accents and chips.',
    swatch: 'linear-gradient(135deg,#4f46e5 0%,#f43f5e 48%,#f59e0b 100%)',
    accent: '#4f46e5',
  },
  brutal: {
    labelKey: 'Tech Brutalism',
    hintKey: 'Thick ink borders, hard offset shadows, raw high contrast.',
    swatch:
      'linear-gradient(135deg,#fde047 0%,#facc15 55%,#f43f5e 56%,#f43f5e 100%)',
    accent: '#facc15',
  },
  y2k: {
    labelKey: 'Y2K Retro',
    hintKey: 'Chrome gradients, pixel accents and pink-cyan star trails.',
    swatch:
      'radial-gradient(100% 90% at 15% 10%,#f472b6 0%,#3b1a55 45%,#120818 80%), radial-gradient(80% 70% at 90% 90%,#38bdf8 0%,transparent 55%)',
    accent: '#f472b6',
  },
  enterprise: {
    labelKey: 'Enterprise Trust',
    hintKey: 'Light blue-slate canvas, clear forms and restrained motion.',
    swatch: 'linear-gradient(160deg,#ffffff 0%,#eef4fc 45%,#dbe8f8 100%)',
    accent: '#1d4ed8',
  },
  christmas: {
    labelKey: 'Christmas Festive',
    hintKey: 'Pine green, berry red, and warm gold with soft snowfall.',
    swatch:
      'radial-gradient(circle at 20% 20%,#fff 0 2%,transparent 3%),linear-gradient(135deg,#f8faf7,#dce9df 55%,#b8d0bd)',
    accent: '#166534',
  },
  'new-year': {
    labelKey: 'New Year Fireworks',
    hintKey: 'Midnight navy, champagne gold, and sparkling fireworks.',
    swatch:
      'radial-gradient(circle at 75% 25%,#f6d58a 0 3%,transparent 4%),linear-gradient(135deg,#fffaf0,#dbe4f5 55%,#1e3a8a)',
    accent: '#1e3a8a',
  },
}

function toSiteTemplate(value: string | undefined): ApiduoSiteTemplateId {
  return (APIDUO_SITE_TEMPLATES as readonly string[]).includes(value ?? '')
    ? (value as ApiduoSiteTemplateId)
    : 'classic'
}

/** What "Restore defaults" puts back: the values a fresh install starts with. */
const DEFAULT_APPEARANCE: ApiduoAppearance = {
  template: 'classic',
  enabled: true,
  style: 'flow',
  color: '',
  speed_ms: 3200,
  ring_px: 1.5,
  tail_deg: 120,
  glow: true,
  holiday: '',
  holiday_from: '',
  holiday_to: '',
  login_slogan: '',
  login_subtitle: '',
  login_domain_slogan: '',
  login_domain: '',
  login_domain_url: '',
  login_domain_enabled: true,
  login_domain_rules: [],
}

/** How many per-domain rules the server accepts (ApiduoLoginRulesMax). */
const DOMAIN_RULES_MAX = 50

/** A rule plus a stable React key; the key never leaves the browser. */
type EditableDomainRule = ApiduoLoginDomainRule & { key: string }

let domainRuleKeySeed = 0
function nextDomainRuleKey(): string {
  domainRuleKeySeed += 1
  return `domain-rule-${domainRuleKeySeed}`
}

/** Stored JSON → editable rules; malformed or legacy values degrade to []. */
function parseDomainRules(raw: string | undefined): EditableDomainRule[] {
  if (!raw) return []
  try {
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    return parsed
      .filter(
        (item): item is ApiduoLoginDomainRule =>
          Boolean(item) &&
          typeof item === 'object' &&
          typeof (item as ApiduoLoginDomainRule).host === 'string'
      )
      .map((rule) => ({ ...rule, key: nextDomainRuleKey() }))
  } catch {
    return []
  }
}

/** Editable rules → stored JSON: trims every value and drops empty fields so
 * the persisted row stays compact and matches what Normalize would write. */
function serializeDomainRules(rules: ApiduoLoginDomainRule[]): string {
  const cleaned = rules.map((rule) => {
    const entry: ApiduoLoginDomainRule = { host: rule.host.trim() }
    const copyFields = [
      'slogan',
      'subtitle',
      'domain_slogan',
      'domain_label',
      'domain_url',
    ] as const
    for (const field of copyFields) {
      const value = rule[field]?.trim()
      if (value) entry[field] = value
    }
    if (typeof rule.domain_enabled === 'boolean') {
      entry.domain_enabled = rule.domain_enabled
    }
    return entry
  })
  return cleaned.length > 0 ? JSON.stringify(cleaned) : ''
}

const COLOR_SWATCHES = [
  { value: '', labelKey: 'Theme' },
  { value: '#e11d48', labelKey: 'Red' },
  { value: '#f97316', labelKey: 'Orange' },
  { value: '#f59e0b', labelKey: 'Amber' },
  { value: '#16a34a', labelKey: 'Green' },
  { value: '#06b6d4', labelKey: 'Teal' },
  { value: '#3b82f6', labelKey: 'Blue' },
  { value: '#8b5cf6', labelKey: 'Violet' },
  { value: '#ec4899', labelKey: 'Pink' },
] as const

function buildState(settings: SiteSettings): ApiduoAppearance {
  return {
    template: toSiteTemplate(settings['apiduo_appearance_setting.template']),
    enabled: settings['apiduo_appearance_setting.enabled'] ?? true,
    style:
      (settings['apiduo_appearance_setting.style'] as ApiduoEffectStyle) ??
      'flow',
    color: settings['apiduo_appearance_setting.color'] ?? '',
    speed_ms: settings['apiduo_appearance_setting.speed_ms'] ?? 3200,
    ring_px: settings['apiduo_appearance_setting.ring_px'] ?? 1.5,
    tail_deg: settings['apiduo_appearance_setting.tail_deg'] ?? 120,
    glow: settings['apiduo_appearance_setting.glow'] ?? true,
    holiday:
      (settings[
        'apiduo_appearance_setting.holiday'
      ] as ApiduoAppearance['holiday']) ?? '',
    holiday_from: settings['apiduo_appearance_setting.holiday_from'] ?? '',
    holiday_to: settings['apiduo_appearance_setting.holiday_to'] ?? '',
    login_slogan: settings['apiduo_appearance_setting.login_slogan'] ?? '',
    login_subtitle: settings['apiduo_appearance_setting.login_subtitle'] ?? '',
    login_domain_slogan:
      settings['apiduo_appearance_setting.login_domain_slogan'] ?? '',
    login_domain: settings['apiduo_appearance_setting.login_domain'] ?? '',
    login_domain_url:
      settings['apiduo_appearance_setting.login_domain_url'] ?? '',
    login_domain_enabled:
      settings['apiduo_appearance_setting.login_domain_enabled'] ?? true,
    login_domain_rules: parseDomainRules(
      settings['apiduo_appearance_setting.login_domain_rules']
    ),
  }
}

function serialize(state: ApiduoAppearance): string {
  return JSON.stringify(state)
}

/**
 * Rounds the two continuous fields the way they are stored. Comparing the raw
 * slider value against a saved integer would otherwise leave the form dirty
 * forever, and send a "change" that the server rounds back to the same number.
 */
function normalize(state: ApiduoAppearance): ApiduoAppearance {
  return {
    ...state,
    speed_ms: Math.round(state.speed_ms),
    tail_deg: Math.round(state.tail_deg),
  }
}

/**
 * The decoration apiduo paints on its own surfaces.
 *
 * The form edits a flat snapshot rather than a preset id. Presets are a way to
 * fill the form quickly, not a runtime binding: once an operator touches a
 * slider the numbers are theirs, and saving a preset name would quietly discard
 * that edit on the next load.
 */
export function AppearanceSettingsSection(props: { settings: SiteSettings }) {
  const { t } = useTranslation()
  const updateOptions = useUpdateOptionsBatch()
  const queryClient = useQueryClient()

  const initial = useMemo(() => buildState(props.settings), [props.settings])
  const [state, setState] = useState<ApiduoAppearance>(initial)
  const [baseline, setBaseline] = useState<ApiduoAppearance>(initial)
  // Saved settings arriving (or refreshing) replace the draft. Applied during
  // render so the form never paints one frame with the previous baseline.
  const [applied, setApplied] = useState(initial)
  if (applied !== initial) {
    setApplied(initial)
    setState(initial)
    setBaseline(initial)
  }

  const dirty = serialize(normalize(state)) !== serialize(normalize(baseline))
  const activePreset = matchPreset(state)

  const patch = (next: Partial<ApiduoAppearance>) =>
    setState((current) => ({ ...current, ...next }))

  const applyPreset = (presetId: string) => {
    const preset = APPEARANCE_PRESETS.find((item) => item.id === presetId)
    if (!preset) return
    setState((current) => ({
      ...presetToAppearance(preset),
      template: current.template,
      enabled: current.enabled,
      // A look describes the effect; the site-wide palette and the sign-in
      // copy are not part of it.
      holiday: current.holiday,
      holiday_from: current.holiday_from,
      holiday_to: current.holiday_to,
      login_slogan: current.login_slogan,
      login_subtitle: current.login_subtitle,
      login_domain_slogan: current.login_domain_slogan,
      login_domain: current.login_domain,
      login_domain_url: current.login_domain_url,
      login_domain_enabled: current.login_domain_enabled,
      login_domain_rules: current.login_domain_rules,
    }))
  }

  const patchRule = (index: number, next: Partial<ApiduoLoginDomainRule>) =>
    setState((current) => ({
      ...current,
      login_domain_rules: current.login_domain_rules.map((rule, i) =>
        i === index ? { ...rule, ...next } : rule
      ),
    }))

  const addRule = () =>
    setState((current) => {
      const rule: EditableDomainRule = { host: '', key: nextDomainRuleKey() }
      return {
        ...current,
        login_domain_rules: [...current.login_domain_rules, rule],
      }
    })

  const removeRule = (index: number) =>
    setState((current) => ({
      ...current,
      login_domain_rules: current.login_domain_rules.filter(
        (_, i) => i !== index
      ),
    }))

  const onSave = async () => {
    if (!dirty) {
      toast.info(t('No changes to save'))
      return
    }
    const next = normalize(state)
    const base = normalize(baseline)
    // Only the fields the operator actually touched: an unchanged field must
    // not reach the audit trail as if it had been rewritten.
    const options: Record<string, string | boolean | number> = {}
    if (next.template !== base.template) {
      options['apiduo_appearance_setting.template'] = next.template
    }
    if (next.enabled !== base.enabled) {
      options['apiduo_appearance_setting.enabled'] = next.enabled
    }
    if (next.style !== base.style) {
      options['apiduo_appearance_setting.style'] = next.style
    }
    if (next.color !== base.color) {
      options['apiduo_appearance_setting.color'] = next.color
    }
    if (next.speed_ms !== base.speed_ms) {
      options['apiduo_appearance_setting.speed_ms'] = next.speed_ms
    }
    if (next.ring_px !== base.ring_px) {
      options['apiduo_appearance_setting.ring_px'] = next.ring_px
    }
    if (next.tail_deg !== base.tail_deg) {
      options['apiduo_appearance_setting.tail_deg'] = next.tail_deg
    }
    if (next.glow !== base.glow) {
      options['apiduo_appearance_setting.glow'] = next.glow
    }
    if (next.holiday !== base.holiday) {
      options['apiduo_appearance_setting.holiday'] = next.holiday
    }
    if (next.holiday_from !== base.holiday_from) {
      options['apiduo_appearance_setting.holiday_from'] = next.holiday_from
    }
    if (next.holiday_to !== base.holiday_to) {
      options['apiduo_appearance_setting.holiday_to'] = next.holiday_to
    }
    if (next.login_slogan !== base.login_slogan) {
      options['apiduo_appearance_setting.login_slogan'] = next.login_slogan
    }
    if (next.login_subtitle !== base.login_subtitle) {
      options['apiduo_appearance_setting.login_subtitle'] = next.login_subtitle
    }
    if (next.login_domain_slogan !== base.login_domain_slogan) {
      options['apiduo_appearance_setting.login_domain_slogan'] =
        next.login_domain_slogan
    }
    if (next.login_domain !== base.login_domain) {
      options['apiduo_appearance_setting.login_domain'] = next.login_domain
    }
    if (next.login_domain_url !== base.login_domain_url) {
      options['apiduo_appearance_setting.login_domain_url'] =
        next.login_domain_url
    }
    if (next.login_domain_enabled !== base.login_domain_enabled) {
      options['apiduo_appearance_setting.login_domain_enabled'] =
        next.login_domain_enabled
    }
    if (
      JSON.stringify(next.login_domain_rules) !==
      JSON.stringify(base.login_domain_rules)
    ) {
      options['apiduo_appearance_setting.login_domain_rules'] =
        serializeDomainRules(next.login_domain_rules)
    }

    if (Object.keys(options).length === 0) {
      setBaseline(next)
      toast.info(t('No changes to save'))
      return
    }

    await updateOptions.mutateAsync({ options })
    setBaseline(next)
    // The runtime reads /api/appearance, not /api/option. Refreshing that query
    // makes the new look visible in this tab without a reload.
    await queryClient.invalidateQueries({ queryKey: ['apiduo-appearance'] })
  }

  // Reset only touches the form. The stored configuration changes when the
  // operator saves, so a misclick is undone by reloading the page.
  const onReset = () => setState(DEFAULT_APPEARANCE)

  return (
    <SettingsSection title={t('Site template')}>
      <SettingsPageFormActions
        onSave={onSave}
        onReset={onReset}
        isSaving={updateOptions.isPending}
        isResetDisabled={!dirty}
        resetLabel='Restore defaults'
      />

      <div className='space-y-8'>
        <div className='space-y-3'>
          <div>
            <Label>{t('Template')}</Label>
            <p className='text-muted-foreground mt-1 text-xs'>
              {t(
                'A site-wide look applied to every visitor: public pages, sign-in and the console. Users still pick light or dark; any template other than Classic replaces their personal colour preset.'
              )}
            </p>
            <p className='text-muted-foreground mt-1 text-xs'>
              {t(
                'It also takes over the sign-in page, the holiday palette and chart colours.'
              )}
            </p>
          </div>
          <div className='grid gap-3 sm:grid-cols-2 xl:grid-cols-3'>
            {APIDUO_SITE_TEMPLATES.map((id) => {
              const option = SITE_TEMPLATE_PREVIEW[id]
              const selected = state.template === id
              return (
                <button
                  key={id}
                  type='button'
                  aria-pressed={selected}
                  onClick={() => patch({ template: id })}
                  className={cn(
                    'group flex items-center gap-3 rounded-xl border p-3 text-left transition-colors',
                    'hover:border-primary/40 hover:bg-primary/5',
                    selected
                      ? 'border-primary/60 bg-primary/5'
                      : 'border-border'
                  )}
                >
                  <span
                    aria-hidden='true'
                    className='relative grid size-16 shrink-0 place-items-center overflow-hidden rounded-lg border border-black/10'
                    style={{ background: option.swatch }}
                  >
                    <span
                      className='h-3 w-9 rounded-full'
                      style={{
                        background: `linear-gradient(90deg, ${option.accent}, #4ed3fb)`,
                      }}
                    />
                    {selected && (
                      <Check className='absolute top-1 right-1 size-3.5 text-white drop-shadow-[0_1px_2px_rgba(0,0,0,.7)]' />
                    )}
                  </span>
                  <span className='min-w-0'>
                    <span className='block text-sm font-medium'>
                      {t(option.labelKey)}
                    </span>
                    <span className='text-muted-foreground mt-0.5 block text-xs leading-snug'>
                      {t(option.hintKey)}
                    </span>
                  </span>
                </button>
              )
            })}
          </div>
        </div>

        <div className='space-y-3'>
          <div>
            <Label>{t('Login page copy')}</Label>
            <p className='text-muted-foreground mt-1 text-xs'>
              {t(
                'Login page copy is site-wide: once filled in, every language shows the same text. Empty fields fall back to the built-in localized default.'
              )}
            </p>
          </div>
          <div className='grid gap-4 sm:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label htmlFor='apiduo-login-slogan'>{t('Main slogan')}</Label>
              <Input
                id='apiduo-login-slogan'
                maxLength={60}
                placeholder={t('All models, one direct API')}
                value={state.login_slogan}
                onChange={(event) =>
                  patch({ login_slogan: event.target.value })
                }
              />
              <p className='text-muted-foreground text-xs'>
                {t('The large gradient headline above the sign-in card.')}
              </p>
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='apiduo-login-subtitle'>{t('Subtitle')}</Label>
              <Input
                id='apiduo-login-subtitle'
                maxLength={120}
                placeholder={t(
                  'Multi-provider, multi-channel, multi-model aggregation'
                )}
                value={state.login_subtitle}
                onChange={(event) =>
                  patch({ login_subtitle: event.target.value })
                }
              />
              <p className='text-muted-foreground text-xs'>
                {t('Shown under the main slogan.')}
              </p>
            </div>
            <div className='sm:col-span-2'>
              <SettingsSwitchField
                controlId='apiduo-login-domain-enabled'
                checked={state.login_domain_enabled}
                onCheckedChange={(checked) =>
                  patch({ login_domain_enabled: checked })
                }
                label={t('Show domain badge')}
                description={t(
                  'Short slogan line plus domain shown in a pill between the subtitle and the sign-in card.'
                )}
              />
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='apiduo-login-domain-slogan'>
                {t('Domain slogan')}
              </Label>
              <Input
                id='apiduo-login-domain-slogan'
                maxLength={60}
                disabled={!state.login_domain_enabled}
                placeholder={t("One API, that's AAPI")}
                value={state.login_domain_slogan}
                onChange={(event) =>
                  patch({ login_domain_slogan: event.target.value })
                }
              />
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Short line shown inside the badge under the subtitle, e.g. 一个 API，就是 AAPI.'
                )}
              </p>
            </div>
            <div className='space-y-1.5'>
              <Label htmlFor='apiduo-login-domain'>{t('Domain label')}</Label>
              <Input
                id='apiduo-login-domain'
                maxLength={64}
                disabled={!state.login_domain_enabled}
                placeholder='aapi.cn'
                value={state.login_domain}
                onChange={(event) =>
                  patch({ login_domain: event.target.value })
                }
              />
              <p className='text-muted-foreground text-xs'>
                {t('Domain shown at the right of the badge, e.g. aapi.cn.')}
              </p>
            </div>
            <div className='space-y-1.5 sm:col-span-2'>
              <Label htmlFor='apiduo-login-domain-url'>
                {t('Domain link')}
              </Label>
              <Input
                id='apiduo-login-domain-url'
                maxLength={300}
                disabled={!state.login_domain_enabled}
                placeholder='https://aapi.cn'
                value={state.login_domain_url}
                onChange={(event) =>
                  patch({ login_domain_url: event.target.value })
                }
              />
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Optional click-through link. Leave empty to link to https://<domain> automatically when the label looks like a domain.'
                )}
              </p>
            </div>
          </div>
        </div>

        <div className='space-y-3'>
          <div className='flex flex-wrap items-start justify-between gap-3'>
            <div>
              <Label>{t('Domain mapping')}</Label>
              <p className='text-muted-foreground mt-1 text-xs'>
                {t(
                  'Show different sign-in copy per hostname. Leave a field empty to inherit the site-wide value above. An exact host wins over *.example.com wildcards; among wildcards the longest suffix wins.'
                )}
              </p>
            </div>
            <button
              type='button'
              disabled={state.login_domain_rules.length >= DOMAIN_RULES_MAX}
              onClick={addRule}
              className={cn(
                'rounded-lg border px-3 py-1.5 text-xs font-medium transition-colors',
                'hover:border-primary/40 hover:bg-primary/5',
                'disabled:pointer-events-none disabled:opacity-50'
              )}
            >
              {t('Add domain rule')}
            </button>
          </div>

          {state.login_domain_rules.length === 0 ? (
            <p className='text-muted-foreground rounded-lg border border-dashed px-3 py-4 text-center text-xs'>
              {t('No domain rules yet.')}
            </p>
          ) : (
            <div className='space-y-3'>
              {(state.login_domain_rules as EditableDomainRule[]).map(
                (rule, index) => (
                  <div
                    key={rule.key}
                    className='space-y-3 rounded-xl border p-3'
                    data-apiduo-domain-rule={index}
                  >
                    <div className='flex flex-wrap items-end gap-3'>
                      <div className='min-w-52 flex-1 space-y-1.5'>
                        <Label htmlFor={`apiduo-login-rule-host-${index}`}>
                          {t('Hostname')}
                        </Label>
                        <Input
                          id={`apiduo-login-rule-host-${index}`}
                          maxLength={253}
                          placeholder='aapi.cn / *.example.com'
                          value={rule.host}
                          onChange={(event) =>
                            patchRule(index, { host: event.target.value })
                          }
                        />
                      </div>
                      <div className='space-y-1.5'>
                        <Label htmlFor={`apiduo-login-rule-badge-${index}`}>
                          {t('Domain badge')}
                        </Label>
                        <div
                          id={`apiduo-login-rule-badge-${index}`}
                          className='flex gap-1'
                        >
                          {(
                            [
                              { value: undefined, label: t('Inherit') },
                              { value: true, label: t('Show badge') },
                              { value: false, label: t('Hide badge') },
                            ] as const
                          ).map((option) => (
                            <button
                              key={String(option.value)}
                              type='button'
                              aria-pressed={
                                rule.domain_enabled === option.value
                              }
                              onClick={() =>
                                patchRule(index, {
                                  domain_enabled: option.value,
                                })
                              }
                              className={cn(
                                'rounded-lg border px-2.5 py-1.5 text-xs font-medium transition-colors',
                                'hover:border-primary/40 hover:bg-primary/5',
                                rule.domain_enabled === option.value
                                  ? 'border-primary/50 bg-primary/5'
                                  : 'border-border'
                              )}
                            >
                              {option.label}
                            </button>
                          ))}
                        </div>
                      </div>
                      <button
                        type='button'
                        onClick={() => removeRule(index)}
                        className='text-muted-foreground hover:text-destructive rounded-lg border px-3 py-1.5 text-xs font-medium transition-colors'
                      >
                        {t('Remove')}
                      </button>
                    </div>
                    <div className='grid gap-3 sm:grid-cols-2'>
                      <div className='space-y-1.5'>
                        <Label htmlFor={`apiduo-login-rule-slogan-${index}`}>
                          {t('Main slogan')}
                        </Label>
                        <Input
                          id={`apiduo-login-rule-slogan-${index}`}
                          maxLength={60}
                          placeholder={t('Inherit site value')}
                          value={rule.slogan ?? ''}
                          onChange={(event) =>
                            patchRule(index, { slogan: event.target.value })
                          }
                        />
                      </div>
                      <div className='space-y-1.5'>
                        <Label htmlFor={`apiduo-login-rule-subtitle-${index}`}>
                          {t('Subtitle')}
                        </Label>
                        <Input
                          id={`apiduo-login-rule-subtitle-${index}`}
                          maxLength={120}
                          placeholder={t('Inherit site value')}
                          value={rule.subtitle ?? ''}
                          onChange={(event) =>
                            patchRule(index, { subtitle: event.target.value })
                          }
                        />
                      </div>
                      <div className='space-y-1.5'>
                        <Label
                          htmlFor={`apiduo-login-rule-domain-slogan-${index}`}
                        >
                          {t('Domain slogan')}
                        </Label>
                        <Input
                          id={`apiduo-login-rule-domain-slogan-${index}`}
                          maxLength={60}
                          placeholder={t('Inherit site value')}
                          value={rule.domain_slogan ?? ''}
                          onChange={(event) =>
                            patchRule(index, {
                              domain_slogan: event.target.value,
                            })
                          }
                        />
                      </div>
                      <div className='space-y-1.5'>
                        <Label
                          htmlFor={`apiduo-login-rule-domain-label-${index}`}
                        >
                          {t('Domain label')}
                        </Label>
                        <Input
                          id={`apiduo-login-rule-domain-label-${index}`}
                          maxLength={64}
                          placeholder={t('Inherit site value')}
                          value={rule.domain_label ?? ''}
                          onChange={(event) =>
                            patchRule(index, {
                              domain_label: event.target.value,
                            })
                          }
                        />
                      </div>
                      <div className='space-y-1.5 sm:col-span-2'>
                        <Label
                          htmlFor={`apiduo-login-rule-domain-url-${index}`}
                        >
                          {t('Domain link')}
                        </Label>
                        <Input
                          id={`apiduo-login-rule-domain-url-${index}`}
                          maxLength={300}
                          placeholder={t('Inherit site value')}
                          value={rule.domain_url ?? ''}
                          onChange={(event) =>
                            patchRule(index, { domain_url: event.target.value })
                          }
                        />
                      </div>
                    </div>
                  </div>
                )
              )}
            </div>
          )}
        </div>

        <div className='space-y-2'>
          <p className='text-xs font-medium'>{t('Appearance effects')}</p>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Decorative highlight painted on the surfaces apiduo adds. It is what makes them readable as one family, and it follows the theme colour unless a colour is chosen below.'
            )}
          </p>
        </div>

        <SettingsFormGrid>
          <SettingsSwitchField
            controlId='apiduo-appearance-enabled'
            checked={state.enabled}
            onCheckedChange={(checked) => patch({ enabled: checked })}
            label={t('Enable appearance effects')}
            description={t(
              'When off, apiduo surfaces render exactly like upstream ones.'
            )}
          />
        </SettingsFormGrid>

        <div className='space-y-3'>
          <Label>{t('Appearance presets')}</Label>
          <div className='grid grid-cols-2 gap-2 sm:grid-cols-3 lg:grid-cols-5'>
            {APPEARANCE_PRESETS.map((preset) => (
              <button
                key={preset.id}
                type='button'
                aria-pressed={activePreset?.id === preset.id}
                onClick={() => applyPreset(preset.id)}
                className={cn(
                  'group relative flex flex-col gap-1 rounded-lg border p-2.5 text-left transition-colors',
                  'hover:border-primary/40 hover:bg-primary/5',
                  activePreset?.id === preset.id
                    ? 'border-primary/50 bg-primary/5'
                    : 'border-border'
                )}
              >
                <span className='flex items-center gap-1.5'>
                  <span
                    className='size-2.5 shrink-0 rounded-full'
                    style={{
                      background: preset.color || 'var(--primary)',
                    }}
                  />
                  <span className='truncate text-xs font-medium'>
                    {t(preset.labelKey)}
                  </span>
                  {activePreset?.id === preset.id && (
                    <Check className='text-primary ml-auto size-3 shrink-0' />
                  )}
                </span>
                <span className='text-muted-foreground line-clamp-2 text-[11px] leading-tight'>
                  {t(preset.hintKey)}
                </span>
              </button>
            ))}
          </div>
        </div>

        <div className='space-y-3'>
          <Label>{t('Highlight colour')}</Label>
          <div className='flex flex-wrap items-center gap-2'>
            {COLOR_SWATCHES.map((swatch) => (
              <button
                key={swatch.value || 'theme'}
                type='button'
                title={t(swatch.labelKey)}
                aria-label={t(swatch.labelKey)}
                aria-pressed={state.color === swatch.value}
                onClick={() => patch({ color: swatch.value })}
                className={cn(
                  'size-7 rounded-full border transition-transform hover:scale-110',
                  state.color === swatch.value
                    ? 'ring-primary ring-offset-background ring-2 ring-offset-2'
                    : 'border-black/10'
                )}
                style={{
                  background: swatch.value || 'var(--primary)',
                }}
              />
            ))}
            <Input
              type='color'
              aria-label={t('Custom colour')}
              className='size-7 cursor-pointer appearance-none rounded-full border border-black/10 bg-transparent p-0 [&::-moz-color-swatch]:rounded-full [&::-moz-color-swatch]:border-0 [&::-webkit-color-swatch]:rounded-full [&::-webkit-color-swatch]:border-0 [&::-webkit-color-swatch-wrapper]:p-0'
              value={state.color || '#3b82f6'}
              onChange={(event) => patch({ color: event.target.value })}
            />
          </div>
        </div>

        <SettingsFormGrid>
          <SettingsFormGridItem span='full'>
            <div className='grid gap-5 sm:grid-cols-3'>
              <div className='space-y-2'>
                <div className='flex items-baseline justify-between'>
                  <Label htmlFor='apiduo-appearance-speed'>
                    {t('One revolution')}
                  </Label>
                  <span className='text-muted-foreground text-xs tabular-nums'>
                    {(state.speed_ms / 1000).toFixed(1)}s
                  </span>
                </div>
                <input
                  id='apiduo-appearance-speed'
                  type='range'
                  min={SPEED_MIN}
                  max={SPEED_MAX}
                  step={100}
                  value={state.speed_ms}
                  onChange={(event) =>
                    patch({ speed_ms: Number(event.target.value) })
                  }
                  className='accent-primary w-full'
                />
              </div>
              <div className='space-y-2'>
                <div className='flex items-baseline justify-between'>
                  <Label htmlFor='apiduo-appearance-ring'>
                    {t('Stroke width')}
                  </Label>
                  <span className='text-muted-foreground text-xs tabular-nums'>
                    {state.ring_px.toFixed(1)}px
                  </span>
                </div>
                <input
                  id='apiduo-appearance-ring'
                  type='range'
                  min={RING_MIN}
                  max={RING_MAX}
                  step={0.1}
                  value={state.ring_px}
                  onChange={(event) =>
                    patch({ ring_px: Number(event.target.value) })
                  }
                  className='accent-primary w-full'
                />
              </div>
              <div className='space-y-2'>
                <div className='flex items-baseline justify-between'>
                  <Label htmlFor='apiduo-appearance-tail'>
                    {t('Highlight length')}
                  </Label>
                  <span className='text-muted-foreground text-xs tabular-nums'>
                    {Math.round(state.tail_deg)}°
                  </span>
                </div>
                <input
                  id='apiduo-appearance-tail'
                  type='range'
                  min={TAIL_MIN}
                  max={TAIL_MAX}
                  step={5}
                  value={state.tail_deg}
                  onChange={(event) =>
                    patch({ tail_deg: Number(event.target.value) })
                  }
                  className='accent-primary w-full'
                />
              </div>
            </div>
          </SettingsFormGridItem>

          <SettingsSwitchField
            controlId='apiduo-appearance-glow'
            checked={state.glow}
            onCheckedChange={(checked) => patch({ glow: checked })}
            label={t('Soft glow')}
            description={t(
              'Adds a bloom around the highlight. Costs one filter pass per surface.'
            )}
          />
        </SettingsFormGrid>

        <AppearancePreview appearance={state} />

        <div className='space-y-3'>
          <div>
            <Label>{t('Holiday skin')}</Label>
            <p className='text-muted-foreground mt-1 text-xs'>
              {t(
                'Recolours the whole console — buttons, links, charts and the effect together. A colour picked above still wins for the effect itself.'
              )}
            </p>
            {state.template !== 'classic' && (
              <p className='text-muted-foreground mt-1 text-xs'>
                {t(
                  'The holiday palette belongs to the Classic template and is ignored while another template is active.'
                )}
              </p>
            )}
          </div>
          <div
            className={cn(
              'flex flex-wrap gap-2',
              state.template !== 'classic' && 'pointer-events-none opacity-50'
            )}
          >
            <button
              type='button'
              aria-pressed={state.holiday === ''}
              disabled={state.template !== 'classic'}
              onClick={() =>
                patch({ holiday: '', holiday_from: '', holiday_to: '' })
              }
              className={cn(
                'rounded-lg border px-3 py-1.5 text-xs font-medium transition-colors',
                'hover:border-primary/40 hover:bg-primary/5',
                state.holiday === ''
                  ? 'border-primary/50 bg-primary/5'
                  : 'border-border'
              )}
            >
              {t('None')}
            </button>
            {APIDUO_HOLIDAYS.map((holiday) => (
              <button
                key={holiday.id}
                type='button'
                aria-pressed={state.holiday === holiday.id}
                onClick={() =>
                  patch({
                    holiday: holiday.id,
                    // Only seed the window when it is empty: an operator who
                    // moved the dates must not have them reset by a re-click.
                    ...(state.holiday_from || state.holiday_to
                      ? {}
                      : { holiday_from: holiday.from, holiday_to: holiday.to }),
                  })
                }
                className={cn(
                  'rounded-lg border px-3 py-1.5 text-xs font-medium transition-colors',
                  'hover:border-primary/40 hover:bg-primary/5',
                  state.holiday === holiday.id
                    ? 'border-primary/50 bg-primary/5'
                    : 'border-border'
                )}
              >
                {t(holiday.labelKey)}
              </button>
            ))}
          </div>
          {state.holiday !== '' && (
            <div
              className={cn(
                'flex flex-wrap items-end gap-3',
                state.template !== 'classic' && 'pointer-events-none opacity-50'
              )}
            >
              <div className='space-y-1'>
                <Label htmlFor='apiduo-holiday-from'>{t('From')}</Label>
                <Input
                  id='apiduo-holiday-from'
                  className='w-28'
                  placeholder='MM-DD'
                  disabled={state.template !== 'classic'}
                  value={state.holiday_from}
                  onChange={(event) =>
                    patch({ holiday_from: event.target.value })
                  }
                />
              </div>
              <div className='space-y-1'>
                <Label htmlFor='apiduo-holiday-to'>{t('To')}</Label>
                <Input
                  id='apiduo-holiday-to'
                  className='w-28'
                  placeholder='MM-DD'
                  disabled={state.template !== 'classic'}
                  value={state.holiday_to}
                  onChange={(event) =>
                    patch({ holiday_to: event.target.value })
                  }
                />
              </div>
              <p className='text-muted-foreground max-w-sm pb-2 text-xs leading-snug'>
                {t(
                  'Month and day only, so the same window works every year. Leave both empty to keep it on until you turn it off.'
                )}
              </p>
            </div>
          )}
        </div>
      </div>
    </SettingsSection>
  )
}

/**
 * Live sample rendered from the form's current numbers.
 *
 * It renders the layer directly instead of going through <ApiduoGlow>, because
 * that component reads the *saved* configuration: the preview has to show what
 * the operator is about to save, not what is currently live.
 */
function AppearancePreview(props: { appearance: ApiduoAppearance }) {
  const { t } = useTranslation()
  const { enabled, style, color, speed_ms, ring_px, tail_deg, glow, holiday } =
    props.appearance

  const vars = {
    '--ap-speed': `${speed_ms}ms`,
    '--ap-ring': `${ring_px}px`,
    '--ap-tail': `${tail_deg}deg`,
    ...(color ? { '--ap-color': color } : {}),
  } as React.CSSProperties

  return (
    <div className='space-y-2'>
      <Label>{t('Preview')}</Label>
      <div className='bg-muted/30 grid gap-3 rounded-lg border p-4 sm:grid-cols-2'>
        <div
          data-ap-surface=''
          data-ap-holiday={holiday || undefined}
          style={vars}
          className={cn(
            'relative overflow-visible rounded-xl border bg-card p-4',
            enabled ? 'border-primary/40' : 'border-border'
          )}
        >
          {enabled && style !== 'none' && (
            <>
              {(style === 'flow' || style === 'rainbow') && (
                <span
                  aria-hidden='true'
                  data-ap-glow={glow ? 'on' : 'off'}
                  className={cn(
                    'ap-glow',
                    style === 'rainbow' && 'ap-glow-rainbow'
                  )}
                />
              )}
              {style === 'spotlight' && (
                <span aria-hidden='true' className='ap-spot' />
              )}
              {style === 'sheen' && (
                <span aria-hidden='true' className='ap-sheen' />
              )}
              {style === 'pulse' && (
                <span aria-hidden='true' className='ap-pulse' />
              )}
            </>
          )}
          <div className='text-sm font-medium'>{t('Advanced Custom')}</div>
          <p className='text-muted-foreground mt-1 text-xs'>
            {t('This is how every apiduo surface will look.')}
          </p>
          <span className='bg-primary text-primary-foreground mt-2 inline-flex rounded-md px-2 py-0.5 text-[11px] font-medium'>
            {t('Accent')}
          </span>
        </div>
        <div className='text-muted-foreground flex flex-col justify-center gap-1 text-xs'>
          <p>
            {t('Style')}:{' '}
            <span className='text-foreground'>{t(STYLE_LABELS[style])}</span>
          </p>
          <p>
            {t('Highlight colour')}:{' '}
            <span className='text-foreground'>
              {color || t('Follow theme')}
            </span>
          </p>
          <p>
            {t('One revolution')}:{' '}
            <span className='text-foreground'>
              {(speed_ms / 1000).toFixed(1)}s
            </span>
          </p>
        </div>
      </div>
    </div>
  )
}
