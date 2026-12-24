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
import { describe, expect, it } from 'vitest'

import {
  EMPTY_WORKBUDDY_LINK_TEMPLATE,
  WORKBUDDY_DEFAULT_PROMPT_MAX_CHARS,
  WORKBUDDY_DEEPLINK_EXPANDED_URL_MAX_CHARS,
  WORKBUDDY_DEEPLINK_PROMPT_TEMPLATE,
  WORKBUDDY_DEEPLINK_URL_TEMPLATE,
  buildWorkBuddyDeepLink,
  buildWorkBuddyImportPrompt,
  maxWorkBuddyExpandedURLLength,
  normalizeWorkBuddyLinkTemplate,
  validateWorkBuddyLinkTemplate,
  workBuddyPromoForGateway,
} from '../workbuddy-deeplink'

const gatewayBaseUrl = 'https://tokenduo.cn/v1'

describe('workBuddyPromoForGateway', () => {
  it.each([
    [gatewayBaseUrl, 'tokenduo', '🔥Token多多就去 Tokenduo.cn'],
    ['https://jieapi.cn/v1', 'jieapi', '🔥Token多多就去 Jieapi.cn'],
    ['invalid URL', 'tokenplan', '🔥Token多多就去 Token Plan'],
  ])('selects the promo for %s', (gateway, label, hover) => {
    expect(workBuddyPromoForGateway(gateway)).toEqual({ label, hover })
  })
})

describe('workbuddy template expanded URL bound', () => {
  it('keeps the built-in prompt inside the backend default prompt budget', () => {
    expect([...WORKBUDDY_DEEPLINK_PROMPT_TEMPLATE].length).toBeLessThanOrEqual(
      WORKBUDDY_DEFAULT_PROMPT_MAX_CHARS
    )
  })

  it('accepts the built-in defaults and rejects templates that can expand past 16384', () => {
    expect(
      maxWorkBuddyExpandedURLLength({
        url_template: WORKBUDDY_DEEPLINK_URL_TEMPLATE,
        prompt_template: WORKBUDDY_DEEPLINK_PROMPT_TEMPLATE,
      })
    ).toBeLessThanOrEqual(WORKBUDDY_DEEPLINK_EXPANDED_URL_MAX_CHARS)

    const heavyPrompt = validateWorkBuddyLinkTemplate({
      prompt_template: '🔥'.repeat(1500),
    })
    expect(heavyPrompt.urlError).toBe(
      'The deep link exceeds the 16384 character limit.'
    )
    expect(heavyPrompt.safeTemplate).toEqual(EMPTY_WORKBUDDY_LINK_TEMPLATE)

    const repeatedPrompt = validateWorkBuddyLinkTemplate({
      url_template: 'workbuddy://task?p={prompt}&q={prompt}',
    })
    expect(repeatedPrompt.urlError).toBe(
      'The deep link exceeds the 16384 character limit.'
    )

    // 8000 个 ASCII 码点：编码后 8000，默认模板下未超 16384。
    expect(
      validateWorkBuddyLinkTemplate({ prompt_template: 'a'.repeat(8000) })
        .urlError
    ).toBe('')
  })

  it('mirrors the backend upper bound for repeated prompt placeholders', () => {
    const template = {
      url_template:
        'workbuddy://task?base={base_url}&key={key}&p={prompt}&q={prompt}',
    }
    expect(maxWorkBuddyExpandedURLLength(template)).toBeGreaterThan(
      WORKBUDDY_DEEPLINK_EXPANDED_URL_MAX_CHARS
    )
    expect(validateWorkBuddyLinkTemplate(template).urlError).toBe(
      'The deep link exceeds the 16384 character limit.'
    )
  })
})

describe('normalizeWorkBuddyLinkTemplate', () => {
  it.each([
    'https://example.org/?prompt={prompt}',
    'javascript:{prompt}',
    'data:text/plain,{prompt}',
    'WorkBuddy://task?prompt={prompt}',
    'workbuddy://task?prompt=missing',
    'workbuddy://task?prompt={prompt}&a=\u0085b',
    'workbuddy://task?prompt={prompt}&a=\u3000b',
    'workbuddy://task?prompt={prompt}&a=\ufeffb',
  ])('drops unsafe or invalid cached URL %s', (url_template) => {
    const template = { url_template, prompt_template: 'custom {key}' }
    expect(normalizeWorkBuddyLinkTemplate(template)).toEqual(
      EMPTY_WORKBUDDY_LINK_TEMPLATE
    )
    const input = { gatewayBaseUrl, apiKey: 'sk-change-me' }
    expect(buildWorkBuddyDeepLink({ ...input, template })).toEqual(
      buildWorkBuddyDeepLink(input)
    )
  })

  it('trims string templates and falls back to empty strings', () => {
    expect(
      normalizeWorkBuddyLinkTemplate({
        url_template: '  workbuddy://task?prompt={prompt}  ',
        prompt_template: '\n网关：{base_url}\n',
      })
    ).toEqual({
      url_template: 'workbuddy://task?prompt={prompt}',
      prompt_template: '网关：{base_url}',
    })
    expect(normalizeWorkBuddyLinkTemplate(null)).toEqual(
      EMPTY_WORKBUDDY_LINK_TEMPLATE
    )
    expect(
      normalizeWorkBuddyLinkTemplate({
        url_template: 42,
        prompt_template: { text: 'x' },
      })
    ).toEqual(EMPTY_WORKBUDDY_LINK_TEMPLATE)
  })
})

describe('buildWorkBuddyDeepLink', () => {
  it('uses the built-in prompt for a URL-only override without rescanning raw values', () => {
    const input = { gatewayBaseUrl, apiKey: 'sk-{label}-{prompt}' }
    const link = buildWorkBuddyDeepLink({
      ...input,
      template: {
        url_template: 'workbuddy://task?key={key}&other={other}&q={prompt}',
      },
    })
    expect(link.prompt).toBe(buildWorkBuddyImportPrompt(input))
    expect(link.url).toBe(
      `workbuddy://task?key=${input.apiKey}&other={other}&q=${encodeURIComponent(link.prompt)}`
    )
  })

  it('encodes a prompt-only override in the default URL and tolerates malformed UTF-16', () => {
    const link = buildWorkBuddyDeepLink({
      gatewayBaseUrl,
      apiKey: 'sk-change-me',
      template: { prompt_template: '\u0085{key}\ud800🔥\ufeff' },
    })
    expect(link.prompt).toBe('sk-change-me\ufffd🔥')
    expect(link.url).toBe(
      WORKBUDDY_DEEPLINK_URL_TEMPLATE.replace(
        '{prompt}',
        encodeURIComponent(link.prompt)
      )
    )
  })

  it('starts wb-models with the entire import prompt in one encoded parameter', () => {
    const apiKey = 'sk-change-me+&%#='
    const link = buildWorkBuddyDeepLink({ gatewayBaseUrl, apiKey })
    const prefix =
      'workbuddy://task?action=start&skills=wb-models&model=default&permissionMode=default&prompt='
    expect(link.url).toBe(prefix + encodeURIComponent(link.prompt))
    const url = new URL(link.url)
    expect(url.protocol).toBe('workbuddy:')
    expect(url.host).toBe('task')
    expect([...url.searchParams]).toEqual([
      ['action', 'start'],
      ['skills', 'wb-models'],
      ['model', 'default'],
      ['permissionMode', 'default'],
      ['prompt', link.prompt],
    ])
    expect(decodeURIComponent(link.url.slice(prefix.length))).toBe(link.prompt)
    expect(link.prompt).toContain(
      `网关：${gatewayBaseUrl}\nAPI Key：${apiKey}\n`
    )
    expect(link.prompt).toContain(`GET ${gatewayBaseUrl}/models`)
    expect(link.prompt).toContain('glm→GLM(lobe:zhipu)')
    expect(link.prompt).toContain('highlight 促销胶囊 tokenduo')
    expect(link.prompt).toContain('🔥Token多多就去 Tokenduo.cn')
    expect(link.prompt).toContain('busyLevel=idle')
    expect(link.prompt).toContain('默认不覆盖同名')
    expect(link.prompt).toMatch(/verify\.py 回读核对$/)
    expect(link.promptChars).toBe([...link.prompt].length)
    expect(link.promptChars).toBeLessThan(8000)
    expect(link.overLimit).toBe(false)
  })

  it('removes trailing gateway slashes before building the link', () => {
    const apiKey = 'sk-change-me'
    expect(
      buildWorkBuddyDeepLink({ gatewayBaseUrl: `${gatewayBaseUrl}/`, apiKey })
        .url
    ).toBe(buildWorkBuddyDeepLink({ gatewayBaseUrl, apiKey }).url)
  })

  it('treats empty template overrides as the built-in default', () => {
    const apiKey = 'sk-change-me'
    const link = buildWorkBuddyDeepLink({
      gatewayBaseUrl,
      apiKey,
      template: { url_template: '   ', prompt_template: '\n' },
    })
    expect(link).toEqual(buildWorkBuddyDeepLink({ gatewayBaseUrl, apiKey }))
  })

  it('fills admin-configured URL and prompt templates with variables', () => {
    const apiKey = 'sk-coding-custom'
    const link = buildWorkBuddyDeepLink({
      gatewayBaseUrl: `${gatewayBaseUrl}/`,
      apiKey,
      template: {
        url_template:
          'workbuddy://task?action=start&skills=wb-models&prompt={prompt}&brand={label}&base={base_url}',
        prompt_template: [
          '网关：{base_url} / 再次：{base_url}',
          'Key：{key}',
          '胶囊：{label}｜{hover}',
        ].join('\n'),
      },
    })
    expect(link.prompt).toBe(
      [
        '网关：https://tokenduo.cn/v1 / 再次：https://tokenduo.cn/v1',
        `Key：${apiKey}`,
        '胶囊：tokenduo｜🔥Token多多就去 Tokenduo.cn',
      ].join('\n')
    )
    expect(link.url).toBe(
      `workbuddy://task?action=start&skills=wb-models&prompt=${encodeURIComponent(link.prompt)}&brand=tokenduo&base=https://tokenduo.cn/v1`
    )
    expect(link.promptChars).toBe([...link.prompt].length)
    expect(link.overLimit).toBe(false)
  })

  it('substitutes each placeholder once without rescanning replaced values', () => {
    const apiKey = 'sk-{label}-{key}'
    const link = buildWorkBuddyDeepLink({
      gatewayBaseUrl,
      apiKey,
      template: {
        url_template: `${WORKBUDDY_DEEPLINK_URL_TEMPLATE}`,
        prompt_template: 'Key：{key}',
      },
    })
    expect(link.prompt).toBe(`Key：${apiKey}`)
  })

  it('keeps unknown placeholders untouched when a custom template uses them', () => {
    const link = buildWorkBuddyDeepLink({
      gatewayBaseUrl,
      apiKey: 'sk-change-me',
      template: { prompt_template: '未知：{something} 网关：{base_url}' },
    })
    expect(link.prompt).toBe('未知：{something} 网关：https://tokenduo.cn/v1')
  })

  it('reports over-limit for custom prompts longer than 8000 code points', () => {
    const link = buildWorkBuddyDeepLink({
      gatewayBaseUrl,
      apiKey: 'sk-change-me',
      template: { prompt_template: '字'.repeat(8001) },
    })
    expect(link.promptChars).toBe(8001)
    expect(link.overLimit).toBe(true)
    expect(link.overLimitReason).toBe('prompt')
    expect(link.url).toBe('')
  })

  it('checks the expanded prompt even when the template fits in 8000 code points', () => {
    // ASCII 模板 7960 码点 + {key}：按 47 字符上界通过静态检查，实际 60 字符密钥使展开后 8020 > 8000。
    const link = buildWorkBuddyDeepLink({
      gatewayBaseUrl,
      apiKey: 'k'.repeat(60),
      template: { prompt_template: `${'a'.repeat(7960)}{key}` },
    })
    expect(link.promptChars).toBe(8020)
    expect(link.overLimit).toBe(true)
    expect(link.overLimitReason).toBe('prompt')
  })

  it('flags an expanded URL longer than 16384 characters even when the prompt fits', () => {
    // 默认模板 + 超长明文令牌（1500 个 emoji）：提示词未超 8000 码点，但编码后 URL 远超 16K。
    const link = buildWorkBuddyDeepLink({
      gatewayBaseUrl,
      apiKey: '🔥'.repeat(1500),
    })
    expect(link.promptChars).toBeLessThanOrEqual(8000)
    expect(link.overLimit).toBe(true)
    expect(link.overLimitReason).toBe('url')
    expect(link.urlChars).toBeGreaterThan(16384)
    expect(link.url).toBe('')
  })

  it('accepts an expanded URL of exactly 16384 characters and flags one more', () => {
    const template = {
      url_template: `workbuddy://task?k={key}&p={prompt}&pad=${'y'.repeat(1900)}`,
      prompt_template: 'a'.repeat(8000),
    }
    const build = (apiKey: string) =>
      buildWorkBuddyDeepLink({ gatewayBaseUrl, apiKey, template })
    const room = 16384 - build('').urlChars

    const atLimit = build('k'.repeat(room))
    expect(atLimit.urlChars).toBe(16384)
    expect(atLimit.overLimit).toBe(false)
    expect(atLimit.overLimitReason).toBeNull()
    expect(atLimit.url).not.toBe('')

    const over = build('k'.repeat(room + 1))
    expect(over.urlChars).toBe(16385)
    expect(over.overLimit).toBe(true)
    expect(over.overLimitReason).toBe('url')
    expect(over.url).toBe('')
  })

  it('accepts 8000 Unicode code points and flags longer prompts', () => {
    const template = buildWorkBuddyImportPrompt({ gatewayBaseUrl, apiKey: '' })
    const apiKey = 'k'.repeat(8000 - [...template].length)
    expect(buildWorkBuddyDeepLink({ gatewayBaseUrl, apiKey })).toMatchObject({
      promptChars: 8000,
      overLimit: false,
    })
    expect(
      buildWorkBuddyDeepLink({ gatewayBaseUrl, apiKey: `${apiKey}k` }).overLimit
    ).toBe(true)
  })
})
