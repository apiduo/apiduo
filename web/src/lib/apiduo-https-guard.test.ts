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

import { httpsRedirectTarget, type LocationLike } from '@/lib/apiduo-https-guard'

function location(overrides: Partial<LocationLike>): LocationLike {
  return {
    protocol: 'http:',
    hostname: 'tokenplan.apiduo.cn',
    host: 'tokenplan.apiduo.cn',
    pathname: '/',
    search: '',
    hash: '',
    ...overrides,
  }
}

describe('httpsRedirectTarget', () => {
  it('upgrades an http production page to https, keeping path, query and hash', () => {
    expect(
      httpsRedirectTarget(
        location({
          pathname: '/sign-in',
          search: '?redirect=%2Fconsole',
          hash: '#top',
        })
      )
    ).toBe('https://tokenplan.apiduo.cn/sign-in?redirect=%2Fconsole#top')
  })

  it('keeps the port when one is present on the host', () => {
    expect(
      httpsRedirectTarget(
        location({ hostname: 'apiduo.cn', host: 'apiduo.cn:8080' })
      )
    ).toBe('https://apiduo.cn:8080/')
  })

  it('leaves https pages alone', () => {
    expect(httpsRedirectTarget(location({ protocol: 'https:' }))).toBeNull()
  })

  it('leaves loopback and private-network hosts on http', () => {
    for (const host of [
      'localhost',
      '127.0.0.1',
      '10.0.0.8',
      '192.168.1.20',
      '172.16.0.2',
      '172.31.255.1',
    ]) {
      expect(
        httpsRedirectTarget(location({ hostname: host, host }))
      ).toBeNull()
    }
  })
})
