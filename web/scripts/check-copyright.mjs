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
import { spawnSync } from 'node:child_process'
import { readFileSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

// Runs the upstream copyright checker and compares its findings against the
// committed baseline of legacy upstream files. Owned files are never allowed in
// the baseline: a new or owned file without the AGPL header still fails.
const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const baselineFile = join(root, 'scripts', 'copyright-baseline.txt')
const result = spawnSync(process.execPath, ['scripts/add-copyright.mjs', '--check'], {
  cwd: root,
  encoding: 'utf8',
})
const output = `${result.stdout || ''}${result.stderr || ''}`
if (result.status === 0) {
  console.log('copyright: ok')
  process.exit(0)
}
const flagged = output
  .split(/\r?\n/)
  .filter((line) => line.startsWith('- '))
  .map((line) => line.slice(2).trim())
  .filter(Boolean)
if (flagged.length === 0) {
  process.stderr.write(output)
  process.exit(result.status || 1)
}
if (process.argv.includes('--update')) {
  writeFileSync(
    baselineFile,
    `# Legacy upstream files whose copyright header predates the fork's enforced header.\n` +
      `# Owned files must carry the AGPL header; this list may only shrink.\n` +
      `# Regenerate after a header cleanup with: node scripts/check-copyright.mjs --update\n${ 
      flagged.sort().join('\n') 
      }\n`
  )
  console.log(`copyright: baseline updated (${flagged.length} legacy files)`)
  process.exit(0)
}
const baseline = new Set(
  readFileSync(baselineFile, 'utf8')
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter((line) => line && !line.startsWith('#'))
)
const unexpected = flagged.filter((file) => !baseline.has(file))
const fixed = [...baseline].filter((file) => !flagged.includes(file))
if (unexpected.length > 0) {
  console.error('copyright: files missing the AGPL header (not in legacy baseline):')
  for (const file of unexpected) console.error(`  ${file}`)
  console.error('Add the AGPL header to these files manually; legacy upstream files stay untouched.')
  process.exit(1)
}
console.log(
  `copyright: ok (${flagged.length} legacy upstream files unchanged${ 
    fixed.length > 0 ? `; ${fixed.length} cleared, run --update to tighten baseline` : '' 
    })`
)
