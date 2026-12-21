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
import {
  convertDetectedLanguage,
  INTERFACE_LANGUAGE_OPTIONS,
  type InterfaceLanguageCode,
} from './languages'

type LocaleResources = { translation: Record<string, string> }
type LocaleModule = { default: LocaleResources }

// Split the large upstream locale from the apiduo overlay: both still load in
// parallel (two requests), but the overlay changes every release while the
// upstream file only changes on an upstream sync, so its long-lived hash stays
// cached for returning visitors instead of being re-downloaded with each deploy.
const loaders: Record<
  InterfaceLanguageCode,
  () => Promise<[LocaleModule, LocaleModule]>
> = {
  en: () =>
    Promise.all([
      import(/* rspackChunkName: "locale-en" */ './locales/en.json'),
      import(/* rspackChunkName: "locale-en-apiduo" */ './apiduo/en.json'),
    ]),
  zhCN: () =>
    Promise.all([
      import(/* rspackChunkName: "locale-zh" */ './locales/zh.json'),
      import(/* rspackChunkName: "locale-zh-apiduo" */ './apiduo/zh.json'),
    ]),
  zhTW: () =>
    Promise.all([
      import(/* rspackChunkName: "locale-zh-TW" */ './locales/zh-TW.json'),
      import(
        /* rspackChunkName: "locale-zh-TW-apiduo" */ './apiduo/zh-TW.json'
      ),
    ]),
  fr: () =>
    Promise.all([
      import(/* rspackChunkName: "locale-fr" */ './locales/fr.json'),
      import(/* rspackChunkName: "locale-fr-apiduo" */ './apiduo/fr.json'),
    ]),
  ru: () =>
    Promise.all([
      import(/* rspackChunkName: "locale-ru" */ './locales/ru.json'),
      import(/* rspackChunkName: "locale-ru-apiduo" */ './apiduo/ru.json'),
    ]),
  ja: () =>
    Promise.all([
      import(/* rspackChunkName: "locale-ja" */ './locales/ja.json'),
      import(/* rspackChunkName: "locale-ja-apiduo" */ './apiduo/ja.json'),
    ]),
  vi: () =>
    Promise.all([
      import(/* rspackChunkName: "locale-vi" */ './locales/vi.json'),
      import(/* rspackChunkName: "locale-vi-apiduo" */ './apiduo/vi.json'),
    ]),
}

export const resources: Partial<
  Record<InterfaceLanguageCode, LocaleResources>
> = {}

export async function loadLocaleResources(
  code: InterfaceLanguageCode
): Promise<LocaleResources> {
  const cached = resources[code]
  if (cached) return cached

  const [upstream, overlay] = await loaders[code]()
  const bundle = {
    translation: {
      ...upstream.default.translation,
      ...overlay.default.translation,
    },
  }
  resources[code] = bundle
  return bundle
}

export function resolveInitialLanguage(
  stored?: string | null,
  languages: readonly string[] = []
): InterfaceLanguageCode {
  for (const value of [stored, ...languages]) {
    if (!value) continue
    const code = convertDetectedLanguage(
      value.trim().toLowerCase().replaceAll('_', '-')
    ).split('-')[0]
    const match = INTERFACE_LANGUAGE_OPTIONS.find(
      (option) => option.code === code
    )
    if (match) return match.code
  }
  return 'en'
}

export function detectLanguage(): InterfaceLanguageCode {
  let stored: string | null = null
  try {
    stored = globalThis.localStorage?.getItem('i18nextLng')
  } catch {
    // Some browsers deny storage access even when the property exists.
  }
  const browser = globalThis.navigator
  return resolveInitialLanguage(
    stored,
    browser ? [...(browser.languages ?? []), browser.language] : []
  )
}
