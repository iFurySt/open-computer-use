import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  createLocator,
  verifyWindow,
  waitForWindow,
  ComputerUseError,
  type Action,
  type ActionResult,
  type ControlSelector,
  type Element,
  type Snapshot
} from '../src/index.js'

const target = { appSessionId: 'mail', windowId: 'inbox' }
const selector = { role: 'AXTextField', hasDescendant: { name: '搜索', role: 'AXButton' } }
const search = (value?: string): Element[] => [
  {
    id: 'field',
    name: '',
    role: 'AXTextField',
    actions: ['setValue'],
    secondaryActions: [],
    ...(value === undefined ? {} : { value })
  },
  { id: 'group', name: '', role: 'AXGroup', parentId: 'field', actions: [], secondaryActions: [] },
  {
    id: 'submit',
    name: '搜索',
    role: 'AXButton',
    parentId: 'group',
    actions: ['click'],
    secondaryActions: []
  }
]
function snapshot(elements: Element[], truncated: ('nodes' | 'depth' | 'text')[] = []): Snapshot {
  return {
    id: 'sample',
    appSessionId: target.appSessionId,
    app: { id: 'mail', name: 'Mail' },
    window: { id: target.windowId, title: 'Inbox' },
    inputChannel: { kind: 'accessibility' },
    tree: { status: 'available', elements, truncated },
    screenshot: { status: 'unavailable', reason: { code: 'CAPTURE_NOT_REQUESTED', message: '' } }
  }
}
function replay(...states: Snapshot[]) {
  let reads = 0
  const writes: Action[] = []
  const client = {
    async getAppState(input: unknown) {
      assert.deepEqual(input, { ...target, includeAX: true, includeScreenshot: false, activation: 'never' })
      return { ...states[Math.min(reads, states.length - 1)]!, id: 'read-' + ++reads }
    },
    async act(action: Action): Promise<ActionResult> {
      writes.push(action)
      return {
        status: 'completed',
        observation: {
          status: 'unavailable',
          reason: { code: 'CAPTURE_FAILED', message: 'Lost the follow-up observation' }
        }
      }
    }
  }
  return { client, writes, reads: () => reads }
}

test('finds a field beyond the first 57 rows by its nested button and refreshes before writing', async (t) => {
  const filler = Array.from({ length: 57 }, (_, i): Element => ({
    id: String(i),
    name: 'row',
    role: 'AXRow',
    actions: [],
    secondaryActions: []
  }))
  const rows = [...filler, ...search('')]
  const fresh = search('').map((e) => ({
    ...e,
    id: 'new-' + e.id,
    ...(e.parentId ? { parentId: 'new-' + e.parentId } : {})
  }))
  const { client, writes } = replay(snapshot(rows), snapshot(fresh))
  const field = createLocator(client, target, selector)
  const result = await field.find()
  assert.equal(result.matchCount, 1)
  assert.equal(result.inspected, 60)
  const bytes = (value: unknown) => Buffer.byteLength(JSON.stringify(value))
  t.diagnostic(
    'Synthetic AX elements: ' + bytes(rows) + ' bytes, locator summary: ' + bytes(result) + ' bytes'
  )
  assert.deepEqual(
    result.matches.map((e) => e.id),
    ['field']
  )
  const receipt = await field.act({ type: 'setValue', value: 'cherry' })
  assert.equal(receipt.status, 'completed')
  assert.equal(receipt.assessment.outcome, 'unverifiable')
  assert.deepEqual(writes, [
    { type: 'setValue', value: 'cherry', appSessionId: 'mail', snapshotId: 'read-2', elementId: 'new-field' }
  ])
})

test('truncation, missing ancestors, cycles and multiple matches cannot authorize writes or prove absence', async () => {
  const other = { ...search()[0]!, id: 'other' }
  for (const state of [
    snapshot(search(), ['nodes']),
    snapshot([], ['depth']),
    snapshot([{ ...other, parentId: 'unknown' }]),
    snapshot([{ ...other, parentId: 'other' }]),
    snapshot([...search(), other])
  ]) {
    const { client, writes } = replay(state)
    const field = createLocator(client, target, { role: 'AXTextField' })
    assert.equal((await field.verify({ exists: false })).status, 'unknown')
    await assert.rejects(field.act({ type: 'setValue', value: 'test' }), {
      code: 'TARGET_UNAVAILABLE',
      effect: 'none'
    })
    assert.equal(writes.length, 0)
  }
})

test('bounded checks distinguish a transient match, stable mismatch, absence and an unreadable value', async () => {
  const initial = snapshot(search('cherry'))
  const changed = snapshot(search('other'))
  const samples = { intervalMs: 1, maxSamples: 3, stableSamples: 2 }
  for (const [states, status] of [
    [[initial, changed, initial], 'unknown'],
    [[initial, changed, changed], 'unsatisfied'],
    [[changed, initial, initial], 'satisfied'],
    [[snapshot(search())], 'unknown']
  ] as const) {
    const { client, reads } = replay(...states)
    const result = await createLocator(client, target, selector).waitFor({ value: 'cherry' }, samples)
    assert.equal(result.status, status)
    assert.equal(result.samples, 3)
    assert.equal(reads(), 3)
  }
  const { client } = replay(snapshot([]))
  assert.equal((await createLocator(client, target, selector).verify({ exists: false })).status, 'satisfied')
})

test('cancellation stops polling and an unexpected window cannot receive input', async () => {
  const controller = new AbortController()
  const { client, reads, writes } = replay(snapshot(search('')))
  const poll = createLocator(client, target, selector).waitFor(
    { value: 'cherry' },
    { signal: controller.signal }
  )
  setImmediate(() => controller.abort())
  await assert.rejects(poll, { code: 'CANCELLED' })
  assert.equal(reads(), 1)
  const wrong = {
    ...client,
    getAppState: async () => ({ ...snapshot(search('')), window: { id: 'other', title: 'Inbox' } })
  }
  await assert.rejects(createLocator(wrong, target, selector).act({ type: 'setValue', value: 'x' }), {
    code: 'TARGET_UNAVAILABLE'
  })
  assert.deepEqual(writes, [])
})

test('limits never hide ambiguity and ancestor matching works out of order', async () => {
  const rows = search().reverse()
  const { client } = replay(snapshot(rows))
  const buttons = createLocator(client, target, {
    action: 'click',
    hasAncestor: { role: 'AXTextField' }
  })
  assert.deepEqual(
    (await buttons.find()).matches.map((e) => e.id),
    ['submit']
  )
  const anyNamed = createLocator(client, target, { name: '' })
  const page = await anyNamed.find({ limit: 1 })
  assert.equal(page.matches.length, 1)
  assert.equal(page.matchCount, 2)
  assert.deepEqual(page.incomplete, [])
  await assert.rejects(anyNamed.find({ limit: 0 }), { code: 'INVALID_ARGUMENT' })
  assert.throws(() => createLocator(client, target, { role: 'AXButton', typo: 'send' } as ControlSelector), {
    code: 'INVALID_ARGUMENT'
  })
})

test('receipts survive window changes, missing AX and stale or truncated readbacks without replay', async () => {
  const { client } = replay(snapshot(search('')))
  const fresh = snapshot(search('cherry'))
  let writes = 0
  for (const state of [
    { ...fresh, window: { id: 'foreign', title: 'Inbox' } },
    { ...fresh, id: 'read-2' },
    snapshot(search('cherry'), ['text']),
    {
      ...fresh,
      tree: { status: 'unavailable', reason: { code: 'PERMISSION_REQUIRED', message: 'Denied' } }
    } as Snapshot,
    fresh
  ]) {
    const field = createLocator(
      {
        ...client,
        async act() {
          writes++
          return { status: 'completed', observation: { status: 'available', snapshot: state } }
        }
      },
      target,
      selector
    )
    const result = await field.act({ type: 'setValue', value: 'cherry' })
    assert.equal(result.status, 'completed')
    assert.equal(result.assessment.outcome, state === fresh ? 'confirmed' : 'unverifiable')
    if (state.window.id === 'foreign') assert.equal(result.observation.status, 'unavailable')
  }
  assert.equal(writes, 5)
})

test('an abort between lookup and dispatch prevents input and denial cannot become a negative match', async () => {
  const controller = new AbortController()
  const { client, writes } = replay(snapshot(search('')))
  const field = createLocator(
    {
      ...client,
      async getAppState() {
        controller.abort()
        return snapshot(search(''))
      }
    },
    target,
    selector
  )
  await assert.rejects(field.act({ type: 'setValue', value: 'x' }, { signal: controller.signal }), {
    code: 'CANCELLED'
  })
  assert.deepEqual(writes, [])
  const unavailable = snapshot([])
  unavailable.tree = { status: 'unavailable', reason: { code: 'PERMISSION_REQUIRED', message: 'Denied' } }
  await assert.rejects(
    createLocator(replay(unavailable).client, target, selector).waitFor({ exists: false }),
    { code: 'PERMISSION_REQUIRED' }
  )
})

test('native control lookup keeps the whole predicate and cannot confuse page size with uniqueness', async () => {
  const { client, reads, writes } = replay(snapshot(search('')))
  const cursor = { snapshotId: 'native', token: 'next' }
  const seen: unknown[] = []
  const field = createLocator(
    {
      ...client,
      async queryControls(input) {
        seen.push(input)
        return {
          ...target,
          snapshotId: 'native',
          matchCount: 2,
          inspected: 90,
          incomplete: [],
          matches: [search('')[0]!],
          ...(input.cursor ? {} : { nextCursor: cursor })
        }
      }
    },
    target,
    selector
  )
  const first = await field.find({ limit: 1 })
  assert.deepEqual(first.nextCursor, cursor)
  const last = await field.find({ limit: 1, cursor })
  assert.equal(last.nextCursor, undefined)
  assert.deepEqual(seen, [
    { ...target, selector, limit: 1 },
    { ...target, selector, limit: 1, cursor }
  ])
  await assert.rejects(field.act({ type: 'setValue', value: 'test' }), { code: 'TARGET_UNAVAILABLE' })
  assert.equal(reads(), 0)
  assert.deepEqual(writes, [])
})

test('a continuation never restarts a legacy query or falls back after access is denied', async () => {
  const { client, reads } = replay(snapshot(search('')))
  const cursor = { snapshotId: 'old', token: 'expired' }
  await assert.rejects(createLocator(client, target, selector).find({ cursor }), {
    code: 'UNSUPPORTED_CAPABILITY'
  })
  const field = createLocator(
    {
      ...client,
      async queryControls() {
        throw new ComputerUseError('PERMISSION_REQUIRED', 'denied')
      }
    },
    target,
    selector
  )
  await assert.rejects(field.find(), { code: 'PERMISSION_REQUIRED' })
  assert.equal(reads(), 0)
})

const marker = { role: 'AXStaticText', name: 'Applied filter' }
const commit = { selector: marker, acceptedValue: 'cherry', rejectedValue: 'invalid' }
function status(value: string, name = marker.name): Element {
  return { id: name, role: marker.role, name, value, actions: [], secondaryActions: [] }
}

test('a field echo cannot prove submission without a separate changed application marker', async () => {
  for (const [before, after, expected] of [
    ['idle', 'cherry', 'committed'],
    ['cherry', 'cherry', 'unproven'],
    ['idle', 'invalid', 'not_committed'],
    ['idle', 'pending', 'unproven']
  ] as const) {
    const { client, reads } = replay(snapshot([...search('old'), status(before)]))
    const post = snapshot([...search('cherry'), status(after)])
    const field = createLocator(
      {
        ...client,
        async act(action) {
          assert.equal(action.snapshotId, 'read-1')
          return { status: 'completed', observation: { status: 'available', snapshot: post } }
        }
      },
      target,
      selector
    )
    const result = await field.act({ type: 'setValue', value: 'cherry' }, { commit })
    assert.equal(result.assessment.outcome, 'confirmed')
    assert.equal(result.assessment.commit, expected)
    assert.equal(reads(), 1)
    assert.ok(!JSON.stringify(result.assessment).includes('cherry'))
  }
})

test('aliased, stale, missing or ambiguous commit evidence never triggers another write', async () => {
  const original = snapshot([...search('old'), status('idle')])
  const post = snapshot([...search('cherry'), status('cherry')])
  for (const state of [
    { ...post, window: { id: 'wrong', title: '' } },
    { ...post, id: 'read-1' },
    snapshot([...search('cherry'), status('cherry')], ['nodes']),
    snapshot([...search('cherry'), status('cherry'), { ...status('cherry'), id: 'second' }]),
    snapshot(search('cherry')),
    undefined
  ]) {
    const { client, writes } = replay(original)
    const field = createLocator(
      {
        ...client,
        async act(action) {
          const receipt = await client.act(action)
          return state
            ? { status: 'completed', observation: { status: 'available', snapshot: state } }
            : receipt
        }
      },
      target,
      selector
    )
    const receipt = await field.act({ type: 'setValue', value: 'cherry' }, { commit })
    assert.equal(receipt.status, 'completed')
    assert.equal(receipt.assessment.commit, 'unproven')
    assert.equal(writes.length, 1)
  }
  const { client, writes } = replay(original)
  const field = createLocator(client, target, selector)
  for (const bad of [
    { ...commit, selector },
    { ...commit, rejectedValue: 'cherry' }
  ]) {
    await assert.rejects(field.act({ type: 'setValue', value: 'cherry' }, { commit: bad }), {
      code: 'INVALID_ARGUMENT'
    })
  }
  assert.equal(writes.length, 0)
})

const conditions = [
  { selector: marker, expect: { value: 'cherry' } },
  { selector: { name: 'Results' }, expect: { value: 'ready' } },
  { selector: { name: 'Loading' }, expect: { exists: false } }
]
test('window conditions require one fresh complete snapshot per sample and two stable successes', async () => {
  const pending = snapshot([status('cherry'), status('loading', 'Results')])
  const wrong = snapshot([status('other'), status('ready', 'Results')])
  const ready = snapshot([status('cherry'), status('ready', 'Results')])
  const { client, reads } = replay(pending, wrong, ready, ready)
  const result = await waitForWindow(client, target, conditions, { intervalMs: 1, maxSamples: 4 })
  assert.equal(result.status, 'satisfied')
  assert.equal(result.samples, 4)
  assert.equal(result.snapshotId, 'read-4')
  assert.equal(reads(), 4)
  const mixed = await waitForWindow(replay(pending, wrong).client, target, conditions, {
    intervalMs: 1,
    maxSamples: 2
  })
  assert.equal(mixed.status, 'unknown')
  const repeated = await waitForWindow({ getAppState: async () => ready }, target, conditions, {
    intervalMs: 1,
    maxSamples: 2
  })
  assert.equal(repeated.status, 'unknown')
  const changed = await createLocator(
    replay(snapshot(search('x')), snapshot(search('y'))).client,
    target,
    selector
  ).waitFor({ value: 'cherry' }, { intervalMs: 1, maxSamples: 2 })
  assert.equal(changed.status, 'unknown')
})

test('window verification propagates denial, cancellation and wrong ownership, and rejects incomplete evidence', async () => {
  const { client, reads } = replay(snapshot([status('cherry'), status('ready', 'Results')], ['depth']))
  assert.equal((await verifyWindow(client, target, conditions)).status, 'unknown')
  await assert.rejects(verifyWindow(client, target, []), { code: 'INVALID_ARGUMENT' })
  await assert.rejects(waitForWindow(client, target, conditions, { signal: AbortSignal.abort() }), {
    code: 'CANCELLED'
  })
  assert.equal(reads(), 1)
  const wrong = { ...snapshot([]), appSessionId: 'different' }
  await assert.rejects(verifyWindow(replay(wrong).client, target, conditions), { code: 'TARGET_UNAVAILABLE' })
  const denied = snapshot([])
  denied.tree = { status: 'unavailable', reason: { code: 'PERMISSION_REQUIRED', message: 'Denied' } }
  await assert.rejects(waitForWindow(replay(denied).client, target, conditions), {
    code: 'PERMISSION_REQUIRED'
  })
})

test('selection readback isolates a changed fragment and never repeats a keyboard write', async () => {
  const edit = { before: '🙂hello world!', start: 8, end: 13, text: '跨Space🙂' }
  for (const [actual, status, reason] of [
    ['🙂hello 跨Space🙂!', 'satisfied', 'matched'],
    ['🙂hello 🙂!', 'unsatisfied', 'partial_input'],
    ['🙂hello 跨Sp!', 'unsatisfied', 'partial_input'],
    ['🙂hello world!', 'unsatisfied', 'mismatch'],
    ['🙂hello !', 'unsatisfied', 'mismatch'],
    ['🙂hello 🙂?', 'unsatisfied', 'mismatch'],
    ['🙂hello Space!', 'unsatisfied', 'mismatch'],
    [undefined, 'unknown', 'no_value']
  ] as const) {
    const { client, writes } = replay(snapshot(search(actual)))
    const result = await createLocator(client, target, selector).waitFor(
      { edit },
      { intervalMs: 1, maxSamples: 2 }
    )
    assert.equal(result.status, status)
    assert.equal(result.reason, reason)
    assert.equal(result.samples, 2)
    assert.ok(!JSON.stringify(result).includes('hello'))
    assert.deepEqual(writes, [])
  }
  const fragment = snapshot(search('🙂hello 🙂!'))
  const done = snapshot(search('🙂hello 跨Space🙂!'))
  const { client } = replay(fragment, done, done)
  const field = createLocator(client, target, selector)
  assert.equal((await field.waitFor({ edit }, { intervalMs: 1, maxSamples: 3 })).status, 'satisfied')
  assert.equal(
    (
      await createLocator(replay(fragment).client, target, selector).verify({
        edit: { ...edit, before: '🙂hello 🙂!', end: 10 }
      })
    ).reason,
    'mismatch'
  )
})

test('invalid UTF-16 selection boundaries fail before observing the window', async () => {
  const { client, reads } = replay(snapshot(search('')))
  const field = createLocator(client, target, selector)
  for (const [start, end] of [
    [-1, 0],
    [0, 1],
    [1, 2],
    [2, 0],
    [0, 3],
    [0.1, 2]
  ] as const) {
    await assert.rejects(field.verify({ edit: { before: '🙂', start, end, text: 'x' } }), {
      code: 'INVALID_ARGUMENT'
    })
  }
  assert.equal(reads(), 0)
})

test('opposite relationship checks share an unordered frame without reversing each other’s traversal', async () => {
  const { client, reads } = replay(snapshot(search('query').reverse()))
  const field = { role: 'AXTextField' }
  const button = { role: 'AXButton' }
  const checks = [
    { selector: { ...field, hasDescendant: button }, expect: { value: 'query' } },
    { selector: { ...button, hasAncestor: field }, expect: { exists: true } },
    { selector: { ...field, hasAncestor: field }, expect: { exists: false } },
    { selector: { ...button, hasDescendant: button }, expect: { exists: false } }
  ]
  assert.equal((await verifyWindow(client, target, checks)).status, 'satisfied')
  assert.equal(reads(), 1)
})
