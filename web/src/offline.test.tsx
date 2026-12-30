import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'
import { Tile } from './Tiles'
import { tileShape } from './tiles'
import { announced, type Given } from './fixtures'
import type { TargetTile } from './dashboard'
import type { Availability, Fn, Ref, Role } from './types'

// The home the Tiles read: every binary Value on since an hour ago, and one Availability.
let availability: Availability = 'online'

vi.mock('./store', () => ({
  useAvailability: () => availability,
  useValue: (r: Ref) => {
    const since = new Date(Date.now() - 3600_000).toISOString()
    return { data: r.capability === 'temperature' ? 21 : true, at: since, since }
  },
  useNow: () => Date.now(),
  useCommand: () => undefined,
  useControl: () => ({ value: undefined, picking: false, set: () => {}, hold: () => {} }),
  useOnCount: () => 0,
}))
vi.mock('./MiniChart', () => ({ MiniChart: () => null }))
vi.mock('./HistorySheet', () => ({ HistorySheet: () => null }))

const cap = (key: string, role: Role, settable = false, type: 'binary' | 'numeric' = 'binary'): Given => ({
  key,
  label: key,
  type,
  access: { observable: true, settable, queryable: false },
  category: 'primary',
  role,
})

// What a Tile of a Device with Functions of kinds, each with caps, shows.
function drawn(...functions: [kind: string, ...caps: Given[]][]) {
  const fns = functions.map(([kind, ...caps]) => ({ target: `device:d/${kind}`, fn: { key: kind, kind, ...announced(...caps) } as Fn }))
  const tile: TargetTile = { subject: 'device:d', name: 'Office', detached: false, health: [], summary: '', fns, shape: tileShape(fns) }
  const html = (a: Availability) => ((availability = a), renderToStaticMarkup(<Tile tile={tile} />))
  return { online: html('online'), offline: html('offline') }
}

test('an offline sensor says it is offline, not occupied, and keeps its reading', () => {
  const { online, offline } = drawn(['occupancy', cap('occupancy', 'state'), cap('temperature', 'reading', false, 'numeric')])
  expect(online).toContain('>now<')
  expect(online).toContain('emerald')
  expect(offline).not.toContain('>now<')
  expect(offline).not.toContain('emerald')
  expect(offline).toContain('offline')
  expect(offline).toContain('21')
})

test('an offline light shows neither on nor off', () => {
  const { online, offline } = drawn(['light', cap('state', 'control', true)])
  expect(online).toContain('aria-checked="true"')
  expect(online).toMatch(/>on</)
  expect(offline).toContain('aria-checked="false"')
  expect(offline).toMatch(/>offline</)
})

test('a Tile of controls shows its toggles off and its state as offline', () => {
  const { online, offline } = drawn(['switch', cap('state', 'control', true)], ['contact', cap('contact', 'state')])
  expect(online).toContain('aria-checked="true"')
  expect(offline).not.toContain('aria-checked="true"')
  expect(offline.match(/offline/g)).toHaveLength(2) // the Tile's note and the state
})
