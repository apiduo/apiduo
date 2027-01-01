import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { describe, expect, test } from 'vitest'

const ROOT = process.cwd()
function merged(lang: string): Record<string, string> {
  const read = (p: string) =>
    JSON.parse(readFileSync(join(ROOT, p), 'utf8')).translation as Record<
      string,
      string
    >
  return {
    ...read(`src/i18n/locales/${lang}.json`),
    ...read(`src/i18n/apiduo/${lang}.json`),
  }
}

describe('Back to Dashboard 文案去重', () => {
  test('简体中文显示「返回仪表板」，不再与顶栏 Console「控制台」重名', () => {
    const m = merged('zh')
    expect(m['Back to Dashboard']).toBe('返回仪表板')
    expect(m['Console']).toBe('控制台')
  })

  test('繁体中文显示「返回儀表板」', () => {
    expect(merged('zh-TW')['Back to Dashboard']).toBe('返回儀表板')
  })
})
