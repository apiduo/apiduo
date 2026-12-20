import i18n from 'i18next'
import LanguageDetector from 'i18next-browser-languagedetector'
import { initReactI18next } from 'react-i18next'

/* APIDUO:i18n:BEGIN */
import {
  convertDetectedLanguage,
  type InterfaceLanguageCode,
} from './languages'
import {
  detectLanguage,
  loadLocaleResources,
  resolveInitialLanguage,
} from './load-locale'

export { resources } from './load-locale'

const initialLanguage = detectLanguage()
/* APIDUO:i18n:END */

i18n
  .use(LanguageDetector)
  .use(initReactI18next)
  .init({
    /* APIDUO:i18n:BEGIN */
    lng: initialLanguage,
    resources: {},
    /* APIDUO:i18n:END */
    fallbackLng: 'en',
    supportedLngs: ['en', 'zhCN', 'fr', 'ru', 'ja', 'vi', 'zhTW'],
    load: 'currentOnly',
    nsSeparator: false, // Allow literal colons in keys (e.g., URLs, labels)
    debug: import.meta.env.DEV,
    interpolation: {
      escapeValue: false, // not needed for react as it escapes by default
    },
    detection: {
      order: ['localStorage', 'navigator'],
      caches: ['localStorage'],
      // Browsers report `zh-CN`/`zh-TW`/`zh`; map them onto our `zhCN`/`zhTW`
      // codes (non-Chinese codes pass through for normal supportedLngs matching).
      convertDetectedLanguage,
    },
  })

/* APIDUO:i18n:BEGIN */
async function loadLocale(code: InterfaceLanguageCode) {
  if (i18n.hasResourceBundle(code, 'translation')) return
  const bundle = await loadLocaleResources(code)
  i18n.addResourceBundle(code, 'translation', bundle.translation)
}

const changeLanguage = i18n.changeLanguage.bind(i18n)
let latestRequest = 0
i18n.changeLanguage = async (language, callback) => {
  const request = ++latestRequest
  let target = language ? resolveInitialLanguage(language) : detectLanguage()
  try {
    await loadLocale(target)
  } catch {
    if (target !== 'en') await loadLocale('en').catch(() => undefined)
    // English source keys still render if both downloads fail.
    target = 'en'
  }

  // A slower earlier download must not undo the user's latest choice.
  if (request !== latestRequest) {
    callback?.(null, i18n.t)
    return i18n.t
  }
  return changeLanguage(target, callback)
}

export const i18nReady = i18n
  .changeLanguage(initialLanguage)
  .catch(() => undefined)
/* APIDUO:i18n:END */

export default i18n
