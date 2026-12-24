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
// APIDUO:i18n-on-demand:BEGIN
// apiduo 的语言包按需加载（src/i18n/load-locale.ts），config.resources 启动时为空；
// 这里直接读磁盘上的上游词库 + apiduo overlay，按运行时同样的合并规则核对。
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

import { describe, expect, test } from 'vitest'

const ROOT = process.cwd()
const LANGS = ['en', 'zh', 'zh-TW', 'fr', 'ru', 'ja', 'vi']

function translation(rel: string): Record<string, string> {
  return JSON.parse(readFileSync(join(ROOT, rel), 'utf8')).translation
}

function mergedTranslation(lang: string): Record<string, string> {
  return {
    ...translation(`src/i18n/locales/${lang}.json`),
    ...translation(`src/i18n/apiduo/${lang}.json`),
  }
}

describe('common usage log table headers', () => {
  test.each(LANGS)(
    '%s gives the Time and Timing columns different headers',
    (lang) => {
      const locale = mergedTranslation(lang)
      expect(locale.Timing).not.toBe(locale.Time)
    }
  )
})
// APIDUO:i18n-on-demand:END
