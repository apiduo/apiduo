// E2E_ROOT_PASSWORD=... node deploy/local/e2e/announcements_e2e.mjs [contracts navigation alerts failureStates editor reader]
// Requires Node 24 and the isolated local web dev server (E2E_PORT defaults to 5199).
// Temporarily replaces the local announcement list. Don't edit announcements concurrently.
import assert from 'node:assert/strict'
import { log, error as logError } from 'node:console'
import { randomUUID } from 'node:crypto'
import { setTimeout as delay } from 'node:timers/promises'

import { launchBrowser } from '../../../web/e2e/lib/browser.ts'

const base = 'http://127.0.0.1:39047'
const web = `http://127.0.0.1:${process.env.E2E_PORT || '5199'}`
const root = {
  username: process.env.E2E_ROOT_USER || 'root',
  password: process.env.E2E_ROOT_PASSWORD,
}
assert(
  root.password && /^http:\/\/127\.0\.0\.1:\d+$/.test(web),
  'Set E2E_ROOT_PASSWORD and a local E2E_PORT'
)
const api = '/api/announcements'
const archive = '/announcements'
const overview = '/dashboard/overview'
const listKey = 'console_setting.announcements'
const screenKey = 'console_setting.screen_key'
const enabledKey = `${listKey}_enabled`
const screen = randomUUID()
const legacy = 'Legacy header\nLegacy body'
const stamp = (minutes) => new Date(Date.now() - minutes * 60000).toISOString()
const post = (id, title, extra = {}) => ({
  id,
  title,
  content: `${title} body`,
  publishDate: stamp(id + 2),
  ...extra,
})
let token
let passed = 0
let failed = 0

async function test(name, run) {
  try {
    await run()
    log('PASS', name)
    passed++
  } catch (error) {
    failed++
    logError(
      'FAIL',
      name,
      error.message,
      error.stack
        .split('\n')
        .find((line) => line.includes('announcements_e2e.mjs'))
    )
  }
}

async function request(
  method,
  path,
  body,
  auth = token,
  headers = {},
  retry = true
) {
  const res = await fetch(base + path, {
    method,
    redirect: 'error',
    signal: AbortSignal.timeout(15000),
    headers: {
      'Content-Type': 'application/json',
      ...(auth && { Authorization: `Bearer ${auth}` }),
      ...headers,
    },
    ...(body !== undefined && {
      body: typeof body === 'string' ? body : JSON.stringify(body),
    }),
  })
  if (res.status === 429 && retry) {
    const seconds = Number(res.headers.get('retry-after')) || 180
    log('Local rate limit, waiting', seconds, 'seconds')
    await delay((seconds + 1) * 1000)
    return request(method, path, body, auth, headers, false)
  }
  return {
    status: res.status,
    payload: await res.json().catch(() => ({})),
    headers: res.headers,
  }
}

async function ok(method, path, body, auth, headers) {
  const { status, payload } = await request(method, path, body, auth, headers)
  if (status !== 200 || !payload.success) {
    const detail = [payload.code, payload.message].filter(Boolean).join(' ')
    throw new Error(
      `${method} ${path.split('?')[0]} HTTP ${status} rejected${detail ? `: ${detail}` : ''}`
    )
  }
  return payload.data
}

const get = (path) => ok('GET', path)
const put = (key, value, expected) =>
  ok('PUT', '/api/option/', {
    key,
    value,
    ...(expected !== undefined && { expected_value: expected }),
  })
const optionValue = async (key) =>
  (await get('/api/option/')).find((item) => item.key === key)?.value
// 公告 option 的整包写必须带当前基线（expected_value），服务端锁内比对后才覆盖。
const seed = async (rows) =>
  put(listKey, JSON.stringify(rows), await optionValue(listKey))
const options = async () =>
  new Map((await get('/api/option/')).map(({ key, value }) => [key, value]))
const ids = (rows) => rows.map((item) => item.id)

async function expectRejected(method, path, body, expected = 200, auth) {
  const { status, payload } = await request(method, path, body, auth)
  assert.equal(status, expected)
  assert.equal(payload.success, false)
}

async function contracts(page) {
  for (const path of ['', '/feed', '/archive', '/legacy-notice']) {
    await test(`anonymous 401 ${path || 'management'}`, () =>
      expectRejected('GET', api + path, undefined, 401, null))
  }
  for (const query of ['', '?k=invalid']) {
    await test(`screen 404 ${query || 'missing'}`, () =>
      expectRejected(
        'GET',
        `/api/display/announcements${query}`,
        undefined,
        404,
        null
      ))
  }
  const row = post(99, 'Original', { updatedAt: stamp(60) })
  const created = await ok('POST', api, row)
  const target = `${api}/${created.id}`
  await test('server assigns id and version', () => {
    assert.equal(created.id, 1)
    assert(Date.parse(created.updatedAt) && created.updatedAt !== row.updatedAt)
  })
  const bad = {
    unknown: { extraField: true },
    source: { source: 'legacy_notice' },
    blank: { content: ' \t' },
    empty: { placements: [] },
    placement: { placements: ['invalid'] },
    phase: { phases: [{ at: stamp(1), title: 'phase', unknown: 1 }] },
    desc: { phases: [{ at: stamp(1), title: 'phase', desc: 4 }] },
    title: { title: false },
    version: { updatedAt: 4 },
    content: { content: {} },
    expiry: { expiresAt: stamp(500) },
    malformed: '{',
    trailing: '{}{}',
  }
  for (const [name, fields] of Object.entries(bad)) {
    for (const method of ['POST', 'PATCH']) {
      const body = typeof fields === 'string' ? fields : { ...row, ...fields }
      await test(`${method} rejects ${name}`, () =>
        expectRejected(method, method === 'POST' ? api : target, body))
    }
  }
  for (const id of ['abc', '0', '-1', '999']) {
    for (const method of ['PATCH', 'DELETE']) {
      await test(`${method} id ${id}`, () =>
        expectRejected(
          method,
          `${api}/${id}`,
          method === 'PATCH' ? {} : undefined,
          id === '999' ? 404 : 200
        ))
    }
  }
  await test('failed writes leave the original intact', async () =>
    assert.deepEqual(await get(api), [created]))
  await test('equivalent PATCH retains version', async () => {
    const same = await ok('PATCH', target, {
      title: row.title,
      placements: ['popover', 'dashboard'],
      updatedAt: stamp(5),
    })
    assert.equal(same.updatedAt, created.updatedAt)
  })
  await test('title PATCH revises version and preserves body', async () => {
    const changed = await ok('PATCH', target, { title: 'Edited' })
    assert.notEqual(changed.updatedAt, created.updatedAt)
    assert.equal(changed.content, row.content)
  })
  await test('delete and repeat', async () => {
    await ok('DELETE', target)
    await expectRejected('DELETE', target, undefined, 404)
    assert.deepEqual(await get(api), [])
  })
  for (const [field, value] of Object.entries({
    content: '  ',
    title: 12,
    type: true,
    placements: ['bad'],
    publishDate: 'bad',
  })) {
    await test(`option rejects ${field}`, async () =>
      expectRejected('PUT', '/api/option/', {
        key: listKey,
        expected_value: await optionValue(listKey),
        value: JSON.stringify([{ ...row, [field]: value }]),
      }))
  }
  await test('option rejects malformed array', async () =>
    expectRejected('PUT', '/api/option/', {
      key: listKey,
      expected_value: await optionValue(listKey),
      value: '[',
    }))
  await test('option write requires the current baseline', async () => {
    const current = await optionValue(listKey)
    const next = JSON.stringify([post(90, 'Baseline protected')])
    const missing = await request('PUT', '/api/option/', {
      key: listKey,
      value: next,
    })
    assert.equal(missing.status, 409)
    assert.equal(missing.payload.success, false)
    assert.equal(missing.payload.code, 'ANNOUNCEMENT_BASELINE_REQUIRED')
    const stale = await request('PUT', '/api/option/', {
      key: listKey,
      expected_value: `${current}stale`,
      value: next,
    })
    assert.equal(stale.status, 409)
    assert.equal(stale.payload.code, 'ANNOUNCEMENT_CONFLICT')
    assert.equal(await optionValue(listKey), current)
  })
  await test('stale baseline cannot overwrite a concurrent single write', async () => {
    const baseline = await optionValue(listKey)
    await seed([])
    const afterSeed = await optionValue(listKey)
    const created = await ok('POST', api, {
      content: 'Concurrent',
      publishDate: stamp(0),
    })
    const stale = await request('PUT', '/api/option/', {
      key: listKey,
      expected_value: afterSeed,
      value: baseline,
    })
    assert.equal(stale.status, 409)
    assert.equal(stale.payload.code, 'ANNOUNCEMENT_CONFLICT')
    assert.deepEqual(ids(await get(api)), [created.id])
    await seed([])
  })
  await test('legacy rows without unique ids get stable ids on read', async () => {
    await seed([
      { content: 'No id', publishDate: stamp(30) },
      { id: 5, content: 'Dup A', publishDate: stamp(31) },
      { id: 5, content: 'Dup B', publishDate: stamp(32) },
    ])
    const normalized = await get(api)
    assert.deepEqual(ids(normalized), [6, 5, 7])
    const stored = await optionValue(listKey)
    assert(stored.includes('"id":6') && stored.includes('"id":7'))
    const patched = await ok('PATCH', `${api}/7`, { title: 'Renamed' })
    assert.equal(patched.content, 'Dup B')
    assert.equal((await get(api))[1].content, 'Dup A')
    await ok('DELETE', `${api}/6`)
    assert.deepEqual(ids(await get(api)), [5, 7])
    await seed([])
  })
  await test('legacy omitted, empty and retired placements survive round trip', async () => {
    const old = [
      post(1, 'Default'),
      post(2, 'Muted', { placements: [] }),
      post(3, 'Retired', { placements: ['login'], expiresAt: stamp(-30) }),
    ]
    await seed(old)
    await ok('PATCH', `${api}/1`, { title: 'Default' })
    assert.deepEqual(await get(api), old)
    assert.deepEqual(ids(await get(`${api}/feed`)), [1])
  })
  await seed([])
  await test('empty Notice cannot import', () =>
    expectRejected('POST', `${api}/import-notice`))
  await put('Notice', legacy)
  await test('legacy copy, idempotency and reimport', async () => {
    const path = `${api}/legacy-notice`
    assert.deepEqual(await get(path), { notice: legacy, imported: false })
    const copy = await ok('POST', `${api}/import-notice`)
    assert.equal(copy.source, 'legacy_notice')
    assert.deepEqual(copy.placements, ['dashboard'])
    assert.equal(copy.title, 'Legacy header')
    assert.equal(copy.content, 'Legacy body')
    assert.deepEqual(await ok('POST', `${api}/import-notice`), copy)
    assert.deepEqual(await get(path), { notice: legacy, imported: true })
    await ok('DELETE', `${api}/${copy.id}`)
    await ok('POST', `${api}/import-notice`)
    assert.equal((await get(api)).length, 1)
  })
  const change = { category: 'changelog', kind: 'fix', placements: ['screen'] }
  const rows = [
    post(1, 'Dashboard', { placements: ['dashboard'] }),
    post(2, 'Bell', { placements: ['popover'] }),
    post(3, 'Banner', { placements: ['banner'] }),
    post(4, 'Screen', { placements: ['screen'] }),
    post(5, 'Later', {
      publishDate: stamp(-30),
      placements: ['dashboard', 'screen'],
    }),
    post(6, 'Ended', {
      expiresAt: stamp(1),
      placements: ['popover', 'screen'],
    }),
    post(7, 'Fix & test', { ...change, updatedAt: stamp(1) }),
    post(8, 'Old', { category: 'changelog', expiresAt: stamp(1) }),
    post(9, 'Unreleased', { ...change, publishDate: stamp(-60) }),
    ...Array.from({ length: 49 }, (_, i) =>
      post(10 + i, `History ${i}`, { placements: [] })
    ),
  ]
  await seed(rows)
  await test('feed is the active console union, not an archive page', async () => {
    assert.deepEqual(
      ids(await get(`${api}/feed?before=${stamp(80)}&limit=1`)),
      [1, 2, 3, 7]
    )
    assert.equal((await get(api)).length, 58)
  })
  await test('TV filters by window, category and placement with private cache', async () => {
    const res = await request(
      'GET',
      `/api/display/announcements?k=${screen}`,
      undefined,
      null
    )
    assert.equal(res.headers.get('cache-control'), 'private, max-age=30')
    assert.deepEqual(ids(res.payload.data.items), [4])
    assert.equal(res.payload.data.poll_seconds, 60)
  })
  await test('archive before cursor, expired retained, no future', async () => {
    const first = (await request('GET', `${api}/archive?limit=3`)).payload
    assert.equal(first.has_more, true)
    assert.deepEqual(ids(first.data), [1, 2, 3])
    const cursor = encodeURIComponent(first.data.at(-1).publishDate)
    const rest = (
      await request('GET', `${api}/archive?limit=200&before=${cursor}`)
    ).payload
    assert.equal(rest.has_more, false)
    assert.deepEqual(ids(rest.data), [4, 6, 7, 8, ...ids(rows.slice(9))])
  })
  for (const query of ['', '?limit=0', '?limit=201&before=bad']) {
    await test(`archive default 50 ${query}`, async () => {
      const data = await get(`${api}/archive${query}`)
      assert.equal(data.length, 50)
      assert.equal(data[0].id, 1)
    })
  }
  await test('anonymous RSS XML, category, escaping, fallback and revised GUID', async () => {
    async function rss() {
      const res = await fetch(`${base + api}/rss`)
      assert.equal(res.status, 200)
      assert.match(res.headers.get('content-type'), /rss\+xml/)
      assert.equal(res.headers.get('cache-control'), 'public, max-age=300')
      return page.evaluate(
        (xml) => {
          const doc = new DOMParser().parseFromString(xml, 'application/xml')
          return [
            ...doc.querySelectorAll('rss[version="2.0"] > channel > item'),
          ].map((item) =>
            ['title', 'category', 'guid'].map(
              (key) => item.querySelector(key)?.textContent ?? null
            )
          )
        },
        await res.text()
      )
    }
    assert.deepEqual(await rss(), [
      ['Fix & test', 'fix', `announcement-7-${rows[6].updatedAt}`],
      [
        'Old',
        null,
        `announcement-8-${rows[7].publishDate.replace(/\.\d+Z$/, 'Z')}`,
      ],
    ])
    const revised = await ok('PATCH', `${api}/7`, { title: 'Revised' })
    assert.deepEqual((await rss())[0], [
      'Revised',
      'fix',
      `announcement-7-${revised.updatedAt}`,
    ])
  })
  await test('single writes drop fields that do not belong to a changelog', async () => {
    const created = await ok('POST', api, {
      ...post(60, 'Normalized changelog', {
        category: 'changelog',
        kind: 'improvement',
      }),
      type: 'warning',
      placements: ['screen'],
      phases: [],
      expiresAt: stamp(-20),
    })
    for (const field of ['type', 'placements', 'phases', 'expiresAt']) {
      assert(!(field in created), `${field} leaked into ${JSON.stringify(created)}`)
    }
    assert.equal(created.kind, 'improvement')
    const converted = await ok('PATCH', `${api}/1`, {
      category: 'changelog',
      kind: 'fix',
      type: 'error',
      placements: ['banner'],
    })
    for (const field of ['type', 'placements', 'phases', 'expiresAt']) {
      assert(!(field in converted), `${field} leaked into ${JSON.stringify(converted)}`)
    }
    assert.equal(converted.kind, 'fix')
  })
}

const sidebar = 'a[data-sidebar="menu-button"][href="/announcements"]'
const bell = '[aria-label="Notifications"]'
const popover = '[data-slot="popover-content"]'
const panel = '[data-slot="scroll-area-viewport"] button'
const dialog = '[role="dialog"]'
const all = 'a[href="/announcements"]'
const desktop = { width: 1440, height: 1000 }
const mobile = { width: 360, height: 800 }
const critical = (id, title, placements) =>
  post(id, title, { type: 'error', placements, updatedAt: stamp(id) })
const change = post(22, 'Changelog', { category: 'changelog', kind: 'fix' })
let page

async function visit(path) {
  await page.goto(web + path, { waitUntil: 'domcontentloaded' })
}
async function visible(selector) {
  return page.waitForSelector(selector, { visible: true })
}
async function find(label, selector = 'button', exact = true) {
  try {
    return await page.waitForFunction(
      (label, selector, exact) =>
        [...document.querySelectorAll(selector)].find((el) => {
          const text = el.innerText.trim()
          return (
            el.getClientRects().length &&
            (exact ? text === label : text.includes(label))
          )
        }),
      {},
      label,
      selector,
      exact
    )
  } catch {
    throw new Error(
      `Missing ${selector} / ${label} on ${new URL(page.url()).pathname}`
    )
  }
}
async function click(...args) {
  const element = await find(...args)
  await element.click()
}
async function badge(text) {
  await page.waitForFunction(
    (selector, count) =>
      document.querySelector(selector)?.innerText.trim() === count,
    {},
    bell,
    text
  )
}
async function openBell() {
  await (await visible(bell)).click()
  await click('Announcements', `${popover} [role=tab]`)
}
async function signIn(account, retry = true) {
  await page.setViewport(desktop)
  await page.evaluateOnNewDocument(() => {
    if (!localStorage.getItem('i18nextLng')) {
      localStorage.setItem('i18nextLng', 'en')
    }
    if (!localStorage.getItem('newapi:theme:v1:mode')) {
      localStorage.setItem('newapi:theme:v1:mode', 'light')
    }
  })
  await visit('/sign-in')
  await visible('input[name=username]')
  await page.type('input[name=username]', account.username)
  await page.type('input[name=password]', account.password)
  const result = page.waitForResponse(
    (r) => new URL(r.url()).pathname === '/api/user/login'
  )
  await page.click('form button[type=submit]')
  const response = await result
  if (response.status() === 429 && retry) {
    const seconds = Number(response.headers()['retry-after']) || 180
    log('Login rate limit, waiting', seconds, 'seconds')
    await delay((seconds + 1) * 1000)
    return signIn(account, false)
  }
  assert.equal(response.status(), 200, `Login HTTP ${response.status()}`)
  const { data, success } = await response.json()
  assert(success && data.access_token, 'Local login rejected')
  await visible(sidebar)
  return data.access_token
}

async function navigation() {
  const shared = post(11, 'Shared', { type: 'ongoing' })
  const bellOnly = post(12, 'Popover only', { placements: ['popover'] })
  const rows = [
    shared,
    bellOnly,
    post(13, 'Dashboard only', { placements: ['dashboard'] }),
    post(14, 'Expired', { type: 'warning', expiresAt: stamp(1) }),
    post(15, 'Tomorrow', { publishDate: stamp(-30) }),
    change,
    ...Array.from({ length: 51 }, (_, i) =>
      post(30 + i, `Archive ${i}`, { placements: [] })
    ),
  ]
  await put('Notice', legacy)
  await seed(rows)
  await test('root General sidebar, active archive and full list beyond 50', async () => {
    await visit(overview)
    const entry = await find('Announcements', sidebar)
    assert(
      await entry.evaluate((el) =>
        /general/i.test(el.closest('[data-sidebar=group]').innerText)
      )
    )
    await entry.click()
    await visible(`${sidebar}[data-active]`)
    await find('Archive 50', 'article', false)
    assert.equal(new URL(page.url()).pathname, archive)
    assert.equal(await page.$$eval('article', (rows) => rows.length), 55)
    assert(
      !(await page.$$eval('article', (rows) =>
        rows.some((el) => /Tomorrow|Changelog/.test(el.innerText))
      ))
    )
    await visible('a[href="/api/announcements/rss"]')
    await click('Warning', '[data-slot=toggle-group-item]')
    await find('Ended', 'article', false)
    assert.equal(await page.$$eval('article', (rows) => rows.length), 1)
    await click('Success', '[data-slot=toggle-group-item]')
    await find('Nothing at this level', 'body', false)
    await click('All', '[data-slot=toggle-group-item]')
    await find('Shared', 'article', false)
    assert(
      await page.evaluate(() =>
        document.documentElement.classList.contains('light')
      )
    )
  })
  await test('mobile English filters and unread bell actions fit the viewport', async () => {
    try {
      await page.setViewport(mobile)
      await visible('[data-sidebar=trigger]')
      const fits = (el) => {
        const box = el.getBoundingClientRect()
        return box.width > 0 && box.left >= 0 && box.right <= innerWidth
      }
      assert(await page.$eval('[data-slot=toggle-group]', fits))
      await openBell()
      await find('Popover only', popover, false)
      for (const label of [
        'Mark all as read',
        'View all announcements',
        'Close',
      ]) {
        const action = await find(label, `${popover} :is(a,button)`)
        assert(await action.evaluate(fits), label)
      }
      await click('Notice', `${popover} [role=tab]`)
      await page.keyboard.press('Escape')
      await page.waitForSelector(popover, { hidden: true })
    } finally {
      await page.setViewport(desktop)
    }
  })
  await test('opening and switching tabs preserves unread count, bell footer navigates', async () => {
    await (await visible('a[data-sidebar][href="/dashboard/overview"]')).click()
    await visible('#featured-announcement-title')
    await badge('3')
    await (await visible(bell)).click()
    await find('Legacy header', popover, false)
    await click('Announcements', `${popover} [role=tab]`)
    const list = await find('Popover only', popover, false)
    assert(
      await list.evaluate(
        (el) =>
          el.innerText.includes('Shared') &&
          !/Dashboard only|Expired|Tomorrow|Changelog/.test(el.innerText)
      )
    )
    await badge('3')
    await click('View all announcements', `${popover} ${all}`)
    await visible(`${sidebar}[data-active]`)
    await page.waitForSelector(popover, { hidden: true })
    await badge('3')
  })
  await test('panel read clears featured and one badge, All navigates', async () => {
    await (await visible('a[data-sidebar][href="/dashboard/overview"]')).click()
    await visible('#featured-announcement-title')
    await find('Dashboard only', panel, false)
    assert(
      !(await page.$$eval(panel, (rows) =>
        rows.some((row) => row.innerText.includes('Popover only'))
      ))
    )
    await click('Shared', panel, false)
    await find('Shared body', dialog, false)
    await page.keyboard.press('Escape')
    await page.waitForSelector(dialog, { hidden: true })
    await badge('2')
    await page.waitForSelector('#featured-announcement-title', { hidden: true })
    await click('All', all)
    await visible(`${sidebar}[data-active]`)
  })
  await test('mark all clears Notice and bell, independent changelog stays', async () => {
    await openBell()
    await click('Mark all as read', `${popover} button`)
    await badge('')
    await page.keyboard.press('Escape')
    await page.waitForSelector(popover, { hidden: true })
    await find('Changelog', 'p', false)
    await click('View')
    await find('Changelog body', 'li', false)
    await page.click('button[aria-label=Close]')
    await page.waitForFunction(
      () => !document.body.innerText.includes('Changelog')
    )
  })
  await test('PATCH title makes a read version unread again', async () => {
    const row = await ok('PATCH', `${api}/12`, { title: 'Revised bell' })
    await visit(archive)
    await badge('1')
    await openBell()
    await find('Revised bell', popover, false)
    await click('Mark all as read', `${popover} button`)
    await badge('')
    const keys = await page.evaluate(
      () =>
        JSON.parse(localStorage.getItem('notification-storage')).state
          .readAnnouncementKeys
    )
    assert(keys.includes(`id:12:${row.updatedAt}`) && !keys.includes('id:12'))
  })
  await test('clicking a bell row marks it read and opens full details', async () => {
    const body = `Full announcement body ${'detail '.repeat(20)}`.trim()
    const detailed = post(70, 'Bell detail', {
      content: body,
      placements: ['popover'],
      updatedAt: stamp(70),
    })
    const other = post(71, 'Bell stay', {
      placements: ['popover'],
      updatedAt: stamp(71),
    })
    await seed([detailed, other])
    await visit(overview)
    await badge('2')
    await openBell()
    await find('Bell detail', popover, false)
    await page.click(`${popover} button[aria-label="Bell detail"]`)
    await find('Full announcement body', dialog, false)
    await page.waitForSelector(popover, { hidden: true })
    await badge('1')
    const keys = await page.evaluate(
      () =>
        JSON.parse(localStorage.getItem('notification-storage')).state
          .readAnnouncementKeys
    )
    assert(keys.includes(`id:70:${detailed.updatedAt}`))
    await page.keyboard.press('Escape')
    await page.waitForSelector(dialog, { hidden: true })
  })
}

async function alerts() {
  const change = post(23, 'Changelog', { category: 'changelog', kind: 'fix' })
  await put('Notice', '')
  const both = critical(101, 'Shared alert', ['dashboard', 'banner', 'popover'])
  const banner = critical(102, 'Banner only', ['banner'])
  const tv = critical(103, 'TV alert', ['screen'])
  await seed([both, tv, change])
  await test('skip and confirm next critical, dashboard yields to matching featured', async () => {
    await visit(overview)
    await find('Shared alert', dialog, false)
    await page.keyboard.press('Escape')
    await find('TV alert', dialog, false)
    await click('I have read', `${dialog} button`)
    await badge('1')
    await find('Shared alert', '#featured-announcement-title')
    assert(
      !(await page.evaluate(() =>
        document.body.innerText.includes('Needs your confirmation')
      ))
    )
    await find('Changelog', 'p', false)
    await (await visible(sidebar)).click()
    await find('Needs your confirmation', 'p', false)
    await click('I have read')
    await badge('')
    await find('Changelog', 'p', false)
    await page.click('a[href="/dashboard/overview"]')
    await find('Shared alert', panel, false)
    assert.equal(await page.$('#featured-announcement-title'), null)
  })
  await test('banner-only critical keeps priority over changelog on overview', async () => {
    await seed([banner, change])
    await visit(overview)
    await find('Banner only', dialog, false)
    await page.keyboard.press('Escape')
    await find('Needs your confirmation', 'p', false)
    assert(
      !(await page.evaluate(() =>
        document.body.innerText.includes('Changelog')
      ))
    )
    await click('I have read')
    await find('Changelog', 'p', false)
  })
  await test('updated critical reopens, modal confirmation clears all reminders', async () => {
    await seed([both])
    await ok('PATCH', `${api}/101`, { title: 'Alert v2' })
    await visit(overview)
    await find('Alert v2', dialog, false)
    await badge('1')
    await click('I have read', `${dialog} button`)
    await badge('')
    await page.waitForSelector('#featured-announcement-title', { hidden: true })
    await find('Alert v2', panel, false)
    await (await visible(sidebar)).click()
    await find('Alert v2', 'article', false)
    assert(
      !(await page.evaluate(() =>
        document.body.innerText.includes('Needs your confirmation')
      ))
    )
  })
  await test('newer ongoing featured must not suppress another critical banner', async () => {
    await seed([
      post(1, 'Maintenance', { type: 'ongoing' }),
      critical(104, 'Different alert', ['dashboard', 'banner']),
    ])
    await visit(overview)
    await find('Different alert', dialog, false)
    await page.keyboard.press('Escape')
    await find('Maintenance', '#featured-announcement-title')
    assert(
      await page.evaluate(() =>
        document.body.innerText.includes('Needs your confirmation')
      )
    )
  })
  await test('TV live page with only screen content', async () => {
    await seed([
      post(1, 'Internal'),
      post(2, 'Public screen', { placements: ['screen'] }),
    ])
    await visit(`/display?k=${screen}`)
    await find('Public screen body', 'body', false)
    assert(
      !(await page.evaluate(() => document.body.innerText.includes('Internal')))
    )
  })
}

async function failureStates() {
  await put('Notice', '')
  await seed([])
  await test('empty bell and empty panel still link to archive', async () => {
    await visit(overview)
    await openBell()
    await find('No system announcements', popover, false)
    await find('View all announcements', `${popover} ${all}`)
    await page.keyboard.press('Escape')
    await find('No announcements at this time', 'body', false)
    await find('All', all)
  })
  await test('pending feed then HTTP 500 shows retry in bell and panel, retry recovers', async () => {
    await seed([post(41, 'Recovered')])
    let release
    const pending = new Promise((resolve) => {
      release = resolve
    })
    let fault = true
    const intercept = async (req) => {
      if (fault && new URL(req.url()).pathname === `${api}/feed`) {
        await pending
        await req.respond({
          status: 500,
          contentType: 'application/json',
          body: '{"success":false}',
        })
      } else await req.continue()
    }
    await page.setRequestInterception(true)
    page.on('request', intercept)
    try {
      await visit(overview)
      await openBell()
      await find('Loading...', popover, false)
      await find('All', all)
      release()
      await find('Retry', `${popover} button`)
      assert.equal(new URL(page.url()).pathname, overview)
      assert.equal(
        await page.$$eval(
          'button',
          (buttons) => buttons.filter((b) => b.innerText === 'Retry').length
        ),
        2
      )
      fault = false
      await click('Retry', `${popover} button`)
      await find('Recovered', popover, false)
      await find('Recovered', panel, false)
    } finally {
      release()
      await page.setRequestInterception(false)
      page.off('request', intercept)
    }
  })
  await test('archive HTTP failure is distinct from empty history and recovers', async () => {
    let fault = true
    const intercept = (req) => {
      if (fault && new URL(req.url()).pathname === `${api}/archive`) {
        return req.respond({
          status: 500,
          contentType: 'application/json',
          body: '{"success":false}',
        })
      }
      return req.continue()
    }
    await page.setRequestInterception(true)
    page.on('request', intercept)
    try {
      await visit(archive)
      await find('Retry')
      assert(
        !(await page.evaluate(() =>
          document.body.innerText.includes('No announcements yet')
        ))
      )
      fault = false
      await click('Retry')
      await find('Recovered', 'article', false)
    } finally {
      await page.setRequestInterception(false)
      page.off('request', intercept)
    }
  })
}

async function editor() {
  await put('Notice', '')
  await seed([])
  await visit('/system-settings/content/announcements')
  const save = async () => {
    await page.waitForSelector(dialog, { hidden: true })
    await page.waitForFunction(() =>
      [...document.querySelectorAll('button')].some(
        (el) => el.innerText === 'Save Settings' && !el.disabled
      )
    )
    const response = page.waitForResponse((r) => {
      const request = r.request()
      const path = new URL(r.url()).pathname
      if (request.method() === 'PUT' && path.startsWith('/api/option')) {
        return true
      }
      return (
        ['POST', 'PATCH', 'DELETE'].includes(request.method()) &&
        path.startsWith('/api/announcements')
      )
    })
    const synced = page.waitForResponse((r) => {
      const request = r.request()
      return (
        request.method() === 'GET' &&
        new URL(r.url()).pathname === '/api/announcements'
      )
    })
    await click('Save Settings')
    assert((await (await response).json()).success)
    await synced
    await page.waitForFunction(() =>
      [...document.querySelectorAll('button')].some(
        (el) => el.innerText === 'Save Settings' && el.disabled
      )
    )
    return get(api)
  }
  const add = async () => {
    await click('Add Announcement')
    await visible(`${dialog} textarea[name=content]`)
  }
  await test('editor validation, draft stays local, publish', async () => {
    await add()
    await page.type('textarea[name=content]', '  ')
    await click('Dashboard panel', `${dialog} label`, false)
    await click('Bell', `${dialog} label`, false)
    await click('Add', `${dialog} button`)
    await find('Content is required', dialog, false)
    await find('Select at least one placement', dialog, false)
    await click('Bell', `${dialog} label`, false)
    await page.type('textarea[name=content]', 'Published draft')
    await click('Add', `${dialog} button`)
    await find('Published draft', 'tr', false)
    assert.deepEqual(await get(api), [])
    const [saved] = await save()
    assert.deepEqual(saved.placements, ['popover'])
    assert.equal(saved.content.trim(), 'Published draft')
  })
  await test('save refreshes already mounted bell without reload', () =>
    badge('1'))
  await test('disable and re-enable refreshes the shell without reload', async () => {
    const toggle = 'label[for="announcements-enabled"]'
    await page.click(toggle)
    await badge('')
    await page.click(toggle)
    await badge('1')
  })
  await test('edit title publishes a new version', async () => {
    const [original] = await get(api)
    await (await visible('button[aria-label=Edit]')).click()
    await visible('input[name=title]')
    await page.type('input[name=title]', 'Editor v2')
    await click('Update', `${dialog} button`)
    await page.waitForSelector(dialog, { hidden: true })
    const [edited] = await save()
    assert.equal(edited.title, 'Editor v2')
    assert.notEqual(edited.updatedAt, original.updatedAt)
  })
  await test('editor changelog kind and hidden fields', async () => {
    await add()
    await click('Feature update', `${dialog} button`)
    await page.click(`${dialog} [role=combobox]`)
    await click('Fix', '[role=option]')
    await page.type('textarea[name=content]', 'Editor fix')
    await click('Add', `${dialog} button`)
    await find('Editor fix', 'tr', false)
    const item = (await save()).find((row) => row.content === 'Editor fix')
    assert.equal(item.category, 'changelog')
    assert.equal(item.kind, 'fix')
    for (const field of ['type', 'placements', 'phases', 'expiresAt']) {
      assert(!(field in item))
    }
  })
  await test('delete draft then publish deletion', async () => {
    const tr = await find('Editor fix', 'tr', false)
    await (await tr.$('button[aria-label="Open menu"]')).click()
    await click('Delete', '[role=menuitem]')
    await click('Delete', '[role=alertdialog] button')
    await page.waitForSelector('[role=alertdialog]', { hidden: true })
    assert.equal((await get(api)).length, 2)
    assert.deepEqual(
      (await save()).map((row) => row.title),
      ['Editor v2']
    )
  })
}

async function reader(browser) {
  const user = {
    username: `ann${randomUUID().slice(0, 10)}`,
    password: `${randomUUID()}Aa1!`,
  }
  await seed([post(1, 'Reader view', { content: 'X'.repeat(350) })])
  await ok('POST', '/api/user/', { ...user, role: 1 })
  const lookup = async () =>
    (await get(`/api/user/search?keyword=${user.username}`)).items.find(
      (row) => row.username === user.username
    )
  try {
    const context = await browser.createBrowserContext()
    page = await context.newPage()
    const auth = await signIn(user)
    await test('ordinary reader can read feed and archive but not manage', async () => {
      for (const path of ['/feed', '/archive']) {
        assert.deepEqual(ids(await ok('GET', api + path, undefined, auth)), [1])
      }
      for (const path of ['', '/legacy-notice']) {
        await expectRejected('GET', api + path, undefined, 403, auth)
      }
    })
    await test('reader sidebar, language switch and mobile dark navigation', async () => {
      await (await find('Announcements', sidebar)).click()
      await find('Reader view', 'article', false)
      await click('Change language', 'header button')
      await click('简体中文', '[role=menuitem]')
      await find('公告', `${sidebar}[data-active]`)
      await page.evaluate(() =>
        localStorage.setItem('newapi:theme:v1:mode', 'dark')
      )
      await page.setViewport(mobile)
      await visit(overview)
      await (await visible('[data-sidebar=trigger]')).click()
      await (await find('公告', sidebar)).click()
      await page.waitForSelector(sidebar, { hidden: true })
      await find('Reader view', 'article', false)
      assert(
        await page.evaluate(() =>
          document.documentElement.classList.contains('dark')
        )
      )
      assert(
        await page.$eval('article', (el) => el.scrollWidth <= el.clientWidth),
        'archive content overflows'
      )
      assert(
        await page.$eval(
          'article p',
          (el) =>
            el.scrollWidth <= el.clientWidth &&
            el.scrollHeight <= el.clientHeight
        ),
        'archive truncates the only copy of a long body'
      )
      await page.click('[aria-label="通知"]')
      await find('查看全部公告', `${popover} ${all}`)
    })
    await context.close()
  } finally {
    const row = await lookup()
    assert(row && row.role === 1, 'temporary reader not found')
    const proof = await ok('POST', '/api/verify', {
      scope: 'admin.user.delete',
      method: 'password',
      password: root.password,
      context: { user_id: row.id },
    })
    await ok('DELETE', `/api/user/${row.id}`, undefined, token, {
      'X-Security-Proof': proof.proof_token,
    })
    assert(!(await lookup()), 'temporary reader remains')
    log('Temporary reader removed')
  }
}

const cases = { contracts, navigation, alerts, failureStates, editor, reader }
const selected = process.argv.slice(2)
assert(
  selected.every((name) => Object.hasOwn(cases, name)),
  'Unknown test group'
)
const browser = await launchBrowser()
try {
  page = await browser.newPage()
  token = await signIn(root)
  page.setDefaultTimeout(6500)
  const before = await options()
  const keys = [listKey, 'Notice', screenKey, enabledKey]
  assert(
    keys.every((key) => before.has(key)),
    'Incomplete local options snapshot'
  )
  const original = JSON.parse(before.get(listKey) || '[]')
  assert(
    Array.isArray(original) &&
      original.every(
        (item) =>
          item.content.trim() &&
          ['title', 'type', 'extra', 'expiresAt', 'updatedAt'].every(
            (k) => !(k in item) || typeof item[k] === 'string'
          )
      ),
    'Cannot restore invalid legacy rows through PUT'
  )
  try {
    if (before.get(enabledKey) !== 'true') await put(enabledKey, true)
    await put(screenKey, screen)
    await put('Notice', '')
    await seed([])
    for (const [name, run] of Object.entries(cases)) {
      if (selected.length && !selected.includes(name)) continue
      await run(name === 'reader' ? browser : page)
    }
  } finally {
    for (const key of keys) {
      await test(`restore ${key}`, async () => {
        for (let attempt = 0; ; attempt++) {
          try {
            await put(key, before.get(key), await optionValue(key))
            break
          } catch (error) {
            if (attempt >= 20) throw error
            await delay(10000)
          }
        }
      })
    }
    const after = await options()
    assert(
      keys.every((key) => before.get(key) === after.get(key)),
      'Local settings not restored'
    )
    log('Restored all four original values')
  }
} catch (error) {
  failed++
  throw error
} finally {
  await browser.close()
  log('PASS', passed, 'FAIL', failed)
  if (failed) process.exitCode = 1
}
