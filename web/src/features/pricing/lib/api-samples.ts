import { replaceModelInPath } from './model-helpers'

export type SampleLanguage = 'curl' | 'python' | 'typescript' | 'javascript'
type SampleContext = {
  baseUrl: string
  modelName: string
  type: string
  path: string
  method: string
}

function sampleBody(ctx: SampleContext): Record<string, unknown> | undefined {
  if (!['POST', 'PUT', 'PATCH'].includes(ctx.method)) return undefined
  const model = ctx.modelName
  const input = 'Explain quantum entanglement in one paragraph.'
  const messages = [{ role: 'user', content: input }]
  switch (ctx.type) {
    case 'openai':
      return { model, messages }
    case 'anthropic':
      return { model, max_tokens: 1024, messages }
    case 'openai-response':
    case 'openai-response-compact':
      return { model, input }
    case 'gemini':
      return { contents: [{ role: 'user', parts: [{ text: input }] }] }
    case 'jina-rerank':
    case 'rerank':
      return {
        model,
        query: 'What is the capital of France?',
        documents: ['Paris is the capital of France.', 'Rome is in Italy.'],
      }
    case 'embeddings':
      return { model, input: 'The food was delicious.' }
    case 'image-generation':
      return {
        model,
        prompt: 'A serene koi pond at sunset.',
        size: '1024x1024',
        n: 1,
      }
    case 'openai-video':
      return { model, prompt: 'Koi swimming in a pond at sunset.' }
    case 'openai-alpha-search':
      return { model, query: 'quantum entanglement' }
    case 'deepseek-tools-search':
      return { query: 'quantum entanglement' }
    case 'deepseek-tools-fetch':
      return { url: 'https://example.com/' }
    default:
      // Custom metadata declares a route and method, but no request schema.
      return ctx.path.includes('{model}') ? undefined : { model }
  }
}

function shellQuote(value: string): string {
  return `'${value.replaceAll("'", "'\\''")}'`
}

export function buildSample(lang: SampleLanguage, ctx: SampleContext): string {
  if (
    !['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'].includes(
      ctx.method
    ) ||
    !ctx.path.startsWith('/')
  ) {
    return ''
  }
  const path = replaceModelInPath(ctx.path, encodeURIComponent(ctx.modelName))
    .replaceAll("'", '%27')
    .replaceAll('\\', '%5C')
    .replaceAll('\n', '%0A')
    .replaceAll('\r', '%0D')
    .replaceAll('\t', '%09')
  let url: URL
  try {
    url = new URL(ctx.baseUrl.replace(/\/$/, '') + path)
  } catch {
    return ''
  }
  if (
    !['http:', 'https:'].includes(url.protocol) ||
    url.username ||
    url.password
  ) {
    return ''
  }
  const body = sampleBody(ctx)
  const data = body ? JSON.stringify(body, null, 2) : undefined
  const headers: Record<string, string> = {}
  if (body) headers['Content-Type'] = 'application/json'
  let keyHeader = 'Authorization'
  let prefix = 'Bearer '
  if (ctx.type === 'gemini') {
    keyHeader = 'x-goog-api-key'
    prefix = ''
  } else if (ctx.type === 'anthropic') {
    keyHeader = 'x-api-key'
    prefix = ''
    headers['anthropic-version'] = '2023-06-01'
  }
  if (lang === 'curl') {
    const method = ctx.method === 'HEAD' ? '--head' : `-X ${ctx.method}`
    return [
      `curl --globoff ${method} ${shellQuote(url.href)}`,
      `-H "${keyHeader}: ${prefix}$NEW_API_KEY"`,
      ...Object.entries(headers).map(
        ([name, value]) => `-H "${name}: ${value}"`
      ),
      ...(data ? [`--data-raw ${shellQuote(data)}`] : []),
    ].join(' \\\n  ')
  }

  const quotedUrl = JSON.stringify(url.href)
  const method = JSON.stringify(ctx.method)
  if (lang === 'python') {
    return [
      ...(data ? ['import json'] : []),
      'import os',
      'from urllib.request import Request, urlopen',
      '',
      `headers = ${JSON.stringify(headers)}`,
      `headers["${keyHeader}"] = "${prefix}" + os.environ["NEW_API_KEY"]`,
      ...(data ? [`body = json.dumps(${data}).encode("utf-8")`] : []),
      `request = Request(${quotedUrl}, method=${method}, headers=headers${data ? ', data=body' : ''})`,
      'with urlopen(request, timeout=120) as response:',
      '    print(response.status, response.read().decode("utf-8"))',
    ].join('\n')
  }

  return [
    'const apiKey = process.env.NEW_API_KEY',
    'if (!apiKey) throw new Error("NEW_API_KEY is required")',
    '',
    `fetch(${quotedUrl}, {`,
    `  method: ${method},`,
    '  headers: {',
    `    "${keyHeader}": ${prefix ? '"Bearer " + ' : ''}apiKey,`,
    ...Object.entries(headers).map(
      ([name, value]) => `    "${name}": "${value}",`
    ),
    '  },',
    ...(data
      ? [`  body: JSON.stringify(${data.replaceAll('\n', '\n  ')}),`]
      : []),
    '}).then(async response => {',
    '  console.log(response.status, await response.text())',
    '})',
  ].join('\n')
}
