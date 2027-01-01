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
import { describe, expect, test } from 'vitest'

import { validateItemLocally } from '../lib'
import {
  restoreSectionToInheritance,
  resolveSections,
  writeSectionToLayer,
} from '../tree-utils'
import type { ContactTree } from '../types'

function sampleTree(): ContactTree {
  return {
    global: {
      fields: { title: 'Global title', enabled: false, reply_hours: '9-18' },
      order: ['sec_anti'],
      sections: {
        sec_anti: {
          id: 'sec_anti',
          title: 'Anti fraud',
          layout: 'cards',
          cols: 1,
          accent: 'brand',
          enabled: true,
          items: [
            { id: 'g1', type: 'info_card', enabled: true, fields: { title: 'safe', desc: 'safe' } },
          ],
        },
      },
    },
    profiles: {
      'dev-api': {
        fields: { title: 'Profile title' },
        order: ['sec_biz'],
        sections: {
          sec_biz: {
            id: 'sec_biz',
            title: 'Biz',
            layout: 'cards',
            cols: 2,
            accent: 'brand',
            enabled: true,
            items: [
              { id: 'p1', type: 'contact_card', enabled: true, fields: { title: 'p1', email: 'p1@example.com' } },
            ],
          },
        },
      },
    },
    sites: {
      main: { fields: {}, sections: {}, order: [] },
    },
  }
}

describe('contact-support three-layer tree utils', () => {
  test('main site inherits profile and global sections with origin labels', () => {
    const secs = resolveSections(sampleTree(), 'main', 'dev-api')
    const byId = Object.fromEntries(secs.map((s) => [s.id, s.origin]))
    expect(byId.sec_biz).toBe('profile')
    expect(byId.sec_anti).toBe('global')
  })

  test('site override replaces whole section without template item residue and does not affect other sites', () => {
    let tree = sampleTree()
    tree = writeSectionToLayer(tree, 'sec_biz', 'dev-api', { kind: 'site', siteKey: 'main' }, (s) => ({
      ...s,
      items: [
        { id: 'only_main', type: 'info_card', enabled: true, fields: { title: 'Only main', desc: 'x' } },
      ],
    }))
    // modify profile afterwards
    const profSec = tree.profiles['dev-api']?.sections?.sec_biz
    if (!profSec) throw new Error('missing profSec')
    profSec.items.push({
      id: 'later_template',
      type: 'info_card',
      enabled: true,
      fields: { title: 'later', desc: 'later' },
    })

    const mainSecs = resolveSections(tree, 'main', 'dev-api')
    const secBiz = mainSecs.find((s) => s.id === 'sec_biz')!
    expect(secBiz.origin).toBe('site')
    expect(secBiz.items.map((i) => i.id)).toEqual(['only_main'])

    // Non-main site still follows template (but public API gate prevents rollout in phase 1)
    const otherSecs = resolveSections(tree, 'tokenduo.cn', 'dev-api')
    const otherBiz = otherSecs.find((s) => s.id === 'sec_biz')!
    expect(otherBiz.origin).toBe('profile')
    expect(otherBiz.items.length).toBe(2)

    // Restore inheritance on main removes override
    tree = restoreSectionToInheritance(tree, 'main', 'sec_biz')
    const restored = resolveSections(tree, 'main', 'dev-api').find((s) => s.id === 'sec_biz')!
    expect(restored.origin).toBe('profile')
    expect(restored.items.length).toBe(2)
  })

  test('local schema validator blocks http QR and javascript links and unapproved emails', () => {
    const t = (s: string) => s
    const qrItem = {
      id: 'q1',
      type: 'wecom_group',
      enabled: true,
      fields: { name: 'group', qr_url: 'http://cdn.example.com/qr.png' },
    }
    expect(validateItemLocally(qrItem, [{ key: 'qr_url', label: 'QR', type: 'url', required: true }], t)).toContain('https://')

    const linkItem = {
      id: 'l1',
      type: 'link_card',
      enabled: true,
      fields: { title: 'link', url: 'javascript:alert(1)' },
    }
    expect(validateItemLocally(linkItem, [], t)).not.toBeNull()

    const mailItem = {
      id: 'm1',
      type: 'contact_card',
      enabled: true,
      fields: { title: 'biz', email: 'not-an-email' },
    }
    expect(validateItemLocally(mailItem, [{ key: 'email', label: 'Email', type: 'email' }], t)).toContain('email')
  })
})
