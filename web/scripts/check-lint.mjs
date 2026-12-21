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
import { execFileSync, spawnSync } from 'node:child_process'
import { readFileSync, writeFileSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

// Runs oxlint on the whole web project and compares the diagnostics with the
// committed baseline of legacy upstream-file findings. Owned files must stay at
// zero findings; upstream files keep their pre-existing debt but may not grow.
const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const repoRoot = join(root, '..')
const baselineFile = join(root, 'scripts', 'lint-baseline.json')
const result = spawnSync(
  process.execPath,
  [
    join(root, 'node_modules', 'oxlint', 'bin', 'oxlint'),
    '-c',
    '.oxlintrc.json',
    '.',
    '--format=json',
  ],
  { cwd: root, encoding: 'utf8', maxBuffer: 64 * 1024 * 1024 }
)
let payload
try {
  payload = JSON.parse(result.stdout || '{}')
} catch {
  process.stderr.write(result.stdout || '')
  process.stderr.write(result.stderr || '')
  console.error('lint: could not parse oxlint JSON output')
  process.exit(1)
}
const diagnostics = Array.isArray(payload.diagnostics) ? payload.diagnostics : []
if (diagnostics.length === 0 && result.status !== 0) {
  process.stderr.write(result.stderr || '')
  console.error('lint: oxlint failed without diagnostics')
  process.exit(result.status || 1)
}

let syncBase = ''
try {
  syncBase = readFileSync(join(repoRoot, '.apiduo', 'sync-base'), 'utf8').trim()
} catch {
  syncBase = ''
}
function isUpstream(file) {
  if (!syncBase) return false
  try {
    execFileSync('git', ['-C', repoRoot, 'cat-file', '-e', `${syncBase}:web/${file}`], {
      stdio: 'ignore',
    })
    return true
  } catch {
    return false
  }
}

const current = new Map()
for (const item of diagnostics) {
  const file = relative(root, join(root, item.filename || '')).replaceAll('\\', '/')
  const key = `${file}|${item.code}`
  current.set(key, (current.get(key) || 0) + 1)
}

function loadBaseline() {
  try {
    const parsed = JSON.parse(readFileSync(baselineFile, 'utf8'))
    const map = new Map()
    for (const [file, rules] of Object.entries(parsed)) {
      for (const [rule, count] of Object.entries(rules)) {
        map.set(`${file}|${rule}`, count)
      }
    }
    return map
  } catch {
    return new Map()
  }
}

if (process.argv.includes('--update')) {
  const owned = [...current.keys()].filter(
    (key) => !isUpstream(key.slice(0, key.indexOf('|')))
  )
  if (owned.length > 0) {
    console.error('lint: refusing to baseline owned-file findings:')
    for (const key of owned.sort()) console.error(`  ${key}`)
    process.exit(1)
  }
  const grouped = {}
  for (const [key, count] of [...current.entries()].sort()) {
    const index = key.lastIndexOf('|')
    const file = key.slice(0, index)
    const rule = key.slice(index + 1)
    grouped[file] ||= {}
    grouped[file][rule] = count
  }
  writeFileSync(baselineFile, `${JSON.stringify(grouped, null, 2)}\n`)
  console.log(`lint: baseline updated (${current.size} entries)`)
  process.exit(0)
}

const baseline = loadBaseline()
const owned = []
const grown = []
const shrunk = []
for (const [key, count] of current) {
  const file = key.slice(0, key.indexOf('|'))
  const allowed = baseline.get(key) || 0
  if (!isUpstream(file)) owned.push(`${key} x${count}`)
  else if (count > allowed) grown.push(`${key}: ${allowed} -> ${count}`)
  else if (count < allowed) shrunk.push(`${key}: ${allowed} -> ${count}`)
}
for (const key of baseline.keys()) {
  if (!current.has(key)) shrunk.push(`${key}: ${baseline.get(key)} -> 0`)
}

if (owned.length > 0 || grown.length > 0) {
  if (owned.length > 0) {
    console.error(`lint: ${owned.length} findings in owned files:`)
    for (const line of owned.sort()) console.error(`  ${line}`)
  }
  if (grown.length > 0) {
    console.error(`lint: ${grown.length} new findings in legacy upstream files:`)
    for (const line of grown.sort()) console.error(`  ${line}`)
  }
  process.exit(1)
}
console.log(
  `lint: ok (owned 0, legacy upstream ${current.size} entries across ${
    new Set([...current.keys()].map((key) => key.slice(0, key.indexOf('|')))).size
  } files${
    shrunk.length > 0 ? `; ${shrunk.length} cleared, run --update to tighten baseline` : ''
  })`
)
