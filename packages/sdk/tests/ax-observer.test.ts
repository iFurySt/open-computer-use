import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  applyAXDelta,
  createAXObserver,
  createLocator,
  verifyWindow,
  type Action,
  type ActionResult,
  type AXView,
  type Element,
  type Snapshot
} from '../src/index.js'

const target = { appSessionId: 'test', windowId: '1' }
const row = (id: string): Element => ({
  id,
  role: 'AXRow',
  name: '结果 ' + id,
  actions: [],
  secondaryActions: []
})
const rows = (count = 32) => Array.from({ length: count }, (_, i) => row(String(i)))
function source(elements = rows()) {
  let serial = 0
  const state: Snapshot = {
    id: '',
    appSessionId: target.appSessionId,
    app: { id: 'app', name: 'Example' },
    window: { id: target.windowId, title: 'Results' },
    inputChannel: { kind: 'accessibility' },
    tree: { status: 'available', elements, truncated: [] },
    screenshot: { status: 'unavailable', reason: { code: 'CAPTURE_NOT_REQUESTED', message: 'Skipped' } }
  }
  return {
    state,
    async getAppState() {
      return structuredClone({ ...state, id: String(++serial) })
    }
  }
}
const bytes = (value: unknown) => Buffer.byteLength(JSON.stringify(value))

test('a single edit on a 5000-row tree replays exactly across an intervening private verification', async (t) => {
  const elements = rows(5000)
  const client = source(elements)
  const observer = createAXObserver(client, { ...target, maxTreeNodes: 5000 })
  const first = await observer.read()
  assert.ok(first.kind === 'full' && first.reason === 'initial')
  elements[4988]!.value = '新结果🙂'
  const check = await verifyWindow(client, target, [
    { selector: { name: elements[4988]!.name }, expect: { value: '新结果🙂' } }
  ])
  assert.equal(check.status, 'satisfied')
  const delta = await observer.read({ since: first.revision })
  assert.equal(delta.kind, 'delta')
  assert.equal(delta.snapshotId, '3')
  assert.notEqual(delta.revision, first.revision)
  assert.deepEqual(delta.updated, [elements[4988]])
  const view = applyAXDelta(first, delta)
  assert.deepEqual(view.elements, elements)
  assert.throws(() => applyAXDelta(view, delta), { code: 'STALE_SNAPSHOT' })
  assert.throws(() => applyAXDelta({ ...first, windowId: 'other' }, delta), { code: 'STALE_SNAPSHOT' })
  const same = await observer.read({ since: view.revision })
  assert.equal(same.kind, 'delta')
  assert.equal(same.revision, view.revision)
  assert.notEqual(same.snapshotId, view.snapshotId)
  assert.deepEqual(applyAXDelta(view, same), { ...view, snapshotId: '4' })
  t.diagnostic(
    'Synthetic AX view: ' +
      bytes(view) +
      ' bytes, one edit: ' +
      bytes(delta) +
      ' bytes, unchanged: ' +
      bytes(same) +
      ' bytes'
  )
  assert.ok(bytes(delta) < bytes(view) / 100)
})

test('replays inserts, deletes, relative order, reparenting, geometry and focus, including unknown focus', async () => {
  const client = source()
  const observer = createAXObserver(client, target)
  const first = await observer.read()
  assert.equal(first.kind, 'full')
  const tree = client.state.tree
  assert.equal(tree.status, 'available')
  const moved = tree.elements.splice(12, 1)[0]!
  tree.elements.splice(3, 1, row('new'), moved)
  tree.elements[8]!.parentId = '0'
  tree.elements[9]!.bounds = { x: 0, y: 0, width: 12, height: 20 }
  tree.focusedElementId = moved.id
  const change = await observer.read({ since: first.revision })
  assert.equal(change.kind, 'delta')
  assert.deepEqual(change.removed, ['3'])
  assert.equal(change.added[0]?.element.id, 'new')
  assert.ok(change.moved.some((m) => m.id === moved.id && m.index === 4))
  for (const e of tree.elements.slice(8, 10)) assert.ok(change.moved.some((m) => m.id === e.id))
  const view = applyAXDelta(first, change)
  assert.deepEqual(view.elements, tree.elements)
  assert.equal(view.focusedElementId, moved.id)
  delete tree.focusedElementId
  const blur = await observer.read({ since: view.revision })
  assert.equal(blur.kind, 'delta')
  assert.notEqual(blur.revision, view.revision)
  assert.equal(applyAXDelta(view, blur).focusedElementId, null)
  assert.throws(() => applyAXDelta(first, { ...change, moved: [{ id: 'missing', index: 4 }] }), {
    code: 'INVALID_ARGUMENT'
  })
})

test('rejects deltas across observers, incomplete trees and a large replacement', async () => {
  const client = source()
  const observer = createAXObserver(client, target)
  const first = await observer.read()
  assert.equal(first.kind, 'full')
  const other = await createAXObserver(client, { ...target, maxTreeDepth: 3 }).read({ since: first.revision })
  assert.ok(other.kind === 'full' && other.reason === 'baseline_missing')
  const tree = client.state.tree
  assert.equal(tree.status, 'available')
  tree.truncated = ['text']
  const partial = await observer.read({ since: first.revision })
  assert.ok(partial.kind === 'full' && partial.reason === 'incomplete')
  assert.deepEqual(partial.incomplete, ['text'])
  tree.truncated = []
  const reset = await observer.read({ since: partial.revision })
  assert.ok(reset.kind === 'full' && reset.reason === 'baseline_missing')
  tree.elements = rows().map((e) => ({ ...e, id: 'new-' + e.id }))
  const replacement = await observer.read({ since: reset.revision })
  assert.ok(replacement.kind === 'full' && replacement.reason === 'delta_too_large')
  tree.elements[1]!.id = tree.elements[0]!.id
  const duplicate = await observer.read({ since: replacement.revision })
  assert.ok(duplicate.kind === 'full' && duplicate.incomplete.includes('hierarchy'))
  tree.elements = [row('a'), { ...row('b'), value: '🙂'.repeat(270000) }]
  const limited = await observer.read()
  assert.ok(limited.kind === 'full' && limited.incomplete.includes('bytes'))
  assert.deepEqual(limited.elements, [row('a')])
})

test('cancellation, overlapping reads and caller mutations cannot replace the private baseline', async () => {
  const client = source()
  const observer = createAXObserver(client, target)
  const first = await observer.read()
  assert.equal(first.kind, 'full')
  const baseline: AXView = structuredClone(first)
  first.elements[0]!.name = 'changed externally'
  const controller = new AbortController()
  const pending = observer.read({ since: first.revision, signal: controller.signal })
  const overlapping = observer.read()
  controller.abort()
  await assert.rejects(pending, { code: 'CANCELLED' })
  await assert.rejects(overlapping, { code: 'INVALID_ARGUMENT' })
  const next = await observer.read({ since: baseline.revision })
  assert.equal(next.kind, 'delta')
  assert.deepEqual(next.updated, [])
  assert.equal(next.revision, baseline.revision)
  client.state.window.id = 'other'
  await assert.rejects(observer.read(), { code: 'TARGET_UNAVAILABLE' })
})

test('unavailable AX breaks comparison and permission refusal stops reading without an empty success', async () => {
  const client = source()
  const observer = createAXObserver(client, target)
  const first = await observer.read()
  client.state.tree = {
    status: 'unavailable',
    reason: { code: 'TARGET_UNAVAILABLE', message: 'Content hidden' }
  }
  const hidden = await observer.read({ since: first.revision })
  assert.ok(hidden.kind === 'full' && hidden.reason === 'incomplete')
  assert.deepEqual(hidden.incomplete, ['unavailable'])
  client.state.tree.reason.code = 'PERMISSION_REQUIRED'
  await assert.rejects(observer.read({ since: hidden.revision }), { code: 'PERMISSION_REQUIRED' })
})

test('a window-wide geometry shift can be replayed without resending every record', async () => {
  const elements = rows().map((e, y) => ({ ...e, bounds: { x: 20, y, width: 120, height: 18 } }))
  const observer = createAXObserver(source(elements), target)
  const first = await observer.read()
  assert.equal(first.kind, 'full')
  for (const element of elements) element.bounds.x++
  const delta = await observer.read({ since: first.revision })
  assert.equal(delta.kind, 'delta')
  assert.equal(delta.updated.length, 0)
  assert.equal(delta.moved.length, elements.length)
  assert.deepEqual(applyAXDelta(first, delta).elements, elements)
  assert.equal(first.elements[0]?.bounds?.x, 20)
})

function editableSource() {
  const elements = rows()
  elements[0] = { ...elements[0]!, name: 'Search', role: 'AXTextField', value: '', actions: ['setValue'] }
  const base = source(elements)
  const writes: Action[] = []
  const client = {
    ...base,
    async act(input: Action): Promise<ActionResult> {
      writes.push(input)
      if (input.type === 'setValue') {
        elements[0]!.value = input.value
        elements[1]!.value = 'accepted'
      }
      return { status: 'completed', observation: { status: 'available', snapshot: await base.getAppState() } }
    }
  }
  return { client, elements, writes }
}

test('revision guard uses one fresh frame for matching and commit evidence without consuming the delta', async () => {
  const { client, writes, elements } = editableSource()
  elements[1]!.value = 'ready'
  const observer = createAXObserver(client, target)
  const first = await observer.read()
  assert.equal(first.kind, 'full')
  const field = createLocator(client, target, { name: 'Search' })
  const result = await field.act(
    { type: 'setValue', value: 'new' },
    {
      ifRevision: { observer, revision: first.revision },
      commit: { selector: { name: elements[1]!.name }, acceptedValue: 'accepted' }
    }
  )
  assert.deepEqual(result.assessment, { outcome: 'confirmed', commit: 'committed' })
  assert.deepEqual(writes, [
    { type: 'setValue', value: 'new', appSessionId: 'test', snapshotId: '2', elementId: '0' }
  ])
  const change = await observer.read({ since: first.revision })
  assert.equal(change.kind, 'delta')
  assert.deepEqual(applyAXDelta(first, change).elements, elements)
  await assert.rejects(
    field.act({ type: 'setValue', value: 'again' }, { ifRevision: { observer, revision: first.revision } }),
    { code: 'STALE_SNAPSHOT', effect: 'none' }
  )
  assert.equal(writes.length, 1)
})

test('revision guard stops writes when focus, other content, order, geometry or coverage changes', async () => {
  for (const change of ['focus', 'other', 'order', 'bounds', 'truncated', 'repeat']) {
    const { client, elements, writes } = editableSource()
    const observer = createAXObserver(client, target)
    const first = await observer.read()
    assert.equal(first.kind, 'full')
    const tree = client.state.tree
    assert.equal(tree.status, 'available')
    if (change === 'focus') tree.focusedElementId = '0'
    if (change === 'other') {
      elements[1]!.value = 'other'
      first.elements[1]!.value = 'other'
    }
    if (change === 'order') elements.reverse()
    if (change === 'bounds') elements[1]!.bounds = { x: 1, y: 1, width: 10, height: 10 }
    if (change === 'truncated') tree.truncated = ['depth']
    if (change === 'repeat') client.getAppState = async () => ({ ...client.state, id: first.snapshotId })
    const field = createLocator(client, target, { name: 'Search' })
    await assert.rejects(
      field.act({ type: 'setValue', value: 'wrong' }, { ifRevision: { observer, revision: first.revision } }),
      { code: 'STALE_SNAPSHOT', effect: 'none' },
      change
    )
    assert.equal(writes.length, 0)
    if (change === 'other') assert.equal((await observer.read({ since: first.revision })).kind, 'delta')
  }
})

test('revision guard rejects partial, foreign and differently limited baselines before dispatch', async () => {
  const { client, writes } = editableSource()
  const observer = createAXObserver(client, target)
  const first = await observer.read()
  const ifRevision = { observer, revision: first.revision }
  const action = { type: 'setValue', value: 'wrong' } as const
  for (const field of [
    createLocator({ ...client }, target, { name: 'Search' }),
    createLocator(client, { ...target, maxTreeNodes: 1200 }, { name: 'Search' }),
    createLocator(client, { ...target, windowId: '2' }, { name: 'Search' })
  ])
    await assert.rejects(field.act(action, { ifRevision }), { code: 'STALE_SNAPSHOT', effect: 'none' })
  const tree = client.state.tree
  assert.equal(tree.status, 'available')
  tree.truncated = ['nodes']
  const partial = await observer.read()
  tree.truncated = []
  const field = createLocator(client, target, { name: 'Search' })
  await assert.rejects(field.act(action, { ifRevision: { observer, revision: partial.revision } }), {
    code: 'STALE_SNAPSHOT'
  })
  assert.equal(writes.length, 0)
})

test('revision guard does not trust shared records from a client that reuses its tree', async () => {
  const { client, elements, writes } = editableSource()
  let serial = 0
  client.getAppState = async () => ({ ...client.state, id: String(++serial) })
  const observer = createAXObserver(client, target)
  const { revision } = await observer.read()
  elements[1]!.name = 'changed behind the caller'
  const field = createLocator(client, target, { name: 'Search' })
  await assert.rejects(
    field.act({ type: 'setValue', value: 'wrong' }, { ifRevision: { observer, revision } }),
    { code: 'STALE_SNAPSHOT', effect: 'none' }
  )
  assert.equal(writes.length, 0)
})

test('revision guard rechecks cancellation and the public baseline after its private read', async () => {
  for (const mode of ['cancel', 'newer-read', 'permission'] as const) {
    const { client, writes } = editableSource()
    const controller = new AbortController()
    const observer = createAXObserver(client, target)
    const { revision } = await observer.read()
    const field = createLocator(client, target, { name: 'Search' })
    const read = client.getAppState
    client.getAppState = async () => {
      const frame = await read()
      client.getAppState = read
      if (mode === 'cancel') controller.abort()
      if (mode === 'newer-read') await observer.read()
      if (mode === 'permission')
        frame.tree = { status: 'unavailable', reason: { code: 'PERMISSION_REQUIRED', message: 'Denied' } }
      return frame
    }
    const code =
      mode === 'cancel' ? 'CANCELLED' : mode === 'permission' ? 'PERMISSION_REQUIRED' : 'STALE_SNAPSHOT'
    await assert.rejects(
      field.act(
        { type: 'setValue', value: 'wrong' },
        { ifRevision: { observer, revision }, signal: controller.signal }
      ),
      { code, effect: 'none' }
    )
    assert.equal(writes.length, 0)
  }
})

test('pointer activity retires identical AX content even without polling for a notice', async () => {
  const { client, writes } = editableSource()
  client.state.pointerRevision = 'before'
  const observer = createAXObserver(client, target)
  const initial = await observer.read()
  client.state.pointerRevision = 'after'
  const field = createLocator(client, target, { name: 'Search' })
  await assert.rejects(field.act({ type: 'setValue', value: 'unexpected' }, {
    ifRevision: { observer, revision: initial.revision }
  }), { code: 'STALE_SNAPSHOT', effect: 'none' })
  assert.deepEqual(writes, [])
  const changed = await observer.read({ since: initial.revision })
  assert.ok(changed.kind === 'full' && changed.reason === 'baseline_missing')
  assert.notEqual(changed.revision, initial.revision)
})
