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
import type {
  OperationContractSummary,
  OperationRoute,
} from '@/lib/operation-contracts'

export type SampleLanguage = 'curl' | 'python' | 'typescript' | 'javascript'

type SampleContext = OperationRoute & {
  baseUrl: string
  endpointType: string
  modelSelector?: OperationContractSummary['model_selector']
  responseKind?: string
  body?: Record<string, unknown>
  stream?: boolean
}

export function sampleAuth(endpointType?: string) {
  if (endpointType === 'gemini') {
    return { keyHeader: 'x-goog-api-key', prefix: '' }
  }
  if (endpointType === 'anthropic') {
    return { keyHeader: 'x-api-key', prefix: '', version: '2023-06-01' }
  }
  return { keyHeader: 'Authorization', prefix: 'Bearer ' }
}

export function validSampleRoute(route: OperationRoute): boolean {
  return (
    ['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'].includes(
      route.method
    ) &&
    route.path?.startsWith('/') &&
    !route.path.includes('{model}')
  )
}

function shellQuote(value: string): string {
  return `'${value.replaceAll("'", "'\\''")}'`
}

export function buildSample(lang: SampleLanguage, ctx: SampleContext): string {
  if (!validSampleRoute(ctx)) return ''
  const path = ctx.path
    .replaceAll("'", '%27')
    .replaceAll('\\', '%5C')
    .replaceAll('\n', '%0A')
    .replaceAll('\r', '%0D')
    .replaceAll('\t', '%09')
  let url: URL
  try {
    const base = new URL(ctx.baseUrl)
    if (base.search || base.hash) return ''
    url = new URL(base.href.replace(/\/$/, '') + path)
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
  const body = ['POST', 'PUT', 'PATCH'].includes(ctx.method)
    ? ctx.body
    : undefined
  const audio = ctx.responseKind === 'audio'
  const data = body ? JSON.stringify(body, null, 2) : undefined
  const headers: Record<string, string> = {}
  if (body) headers['Content-Type'] = 'application/json'
  const { keyHeader, prefix, version } = sampleAuth(ctx.endpointType)
  if (version) headers['anthropic-version'] = version
  if (lang === 'curl') {
    const method = ctx.method === 'HEAD' ? '--head' : `-X ${ctx.method}`
    return [
      `curl --globoff ${method} ${shellQuote(url.href)}`,
      `-H "${keyHeader}: ${prefix}$NEW_API_KEY"`,
      ...Object.entries(headers).map(
        ([name, value]) => `-H "${name}: ${value}"`
      ),
      ...(audio ? ['--output speech.bin'] : []),
      ...(ctx.stream ? ['--no-buffer'] : []),
      ...(data ? [`--data-raw ${shellQuote(data)}`] : []),
    ].join(' \\\n  ')
  }

  const quotedUrl = JSON.stringify(url.href)
  const method = JSON.stringify(ctx.method)
  if (lang === 'python') {
    let output = ['    print(response.status, response.read().decode("utf-8"))']
    if (audio) {
      output = [
        '    with open("speech.bin", "wb") as output:',
        '        output.write(response.read())',
      ]
    } else if (ctx.stream) {
      output = [
        '    for line in response:',
        '        print(line.decode("utf-8"), end="", flush=True)',
      ]
    }
    return [
      'import os',
      'from urllib.request import Request, urlopen',
      '',
      `headers = ${JSON.stringify(headers)}`,
      `headers["${keyHeader}"] = "${prefix}" + os.environ["NEW_API_KEY"]`,
      // Escape apostrophes as JSON so a raw Python string cannot end inside the payload.
      ...(data
        ? [`body = r'''${data.replaceAll("'", '\\u0027')}'''.encode("utf-8")`]
        : []),
      `request = Request(${quotedUrl}, method=${method}, headers=headers${data ? ', data=body' : ''})`,
      'with urlopen(request, timeout=120) as response:',
      ...output,
    ].join('\n')
  }

  let output = ['  console.log(response.status, await response.text())']
  if (audio) {
    output = [
      '  const audio = await response.arrayBuffer()',
      '  console.log(response.status, audio)',
    ]
  } else if (ctx.stream) {
    output = [
      '  if (!response.body) throw new Error("Missing response body")',
      '  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()',
      '  while (true) {',
      '    const { done, value } = await reader.read()',
      '    if (done) break',
      '    process.stdout.write(value)',
      '  }',
    ]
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
    ...output,
    '})',
  ].join('\n')
}
