import assert from 'node:assert/strict'
import { execFileSync, spawn } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { test } from 'node:test'
import { isDeepStrictEqual } from 'node:util'
import { setTimeout as delay } from 'node:timers/promises'
import { ComputerUse, createDesktopCoordinator, applyAXDelta, createAXObserver, createLocator, verifyWindow, waitForWindow } from '../packages/sdk/dist/index.js'

const enabled = process.platform === 'darwin' && process.env.OPEN_COMPUTER_USE_RUN_SDK_DESKTOP_LIVE_TEST === '1'
const runtimePath = resolve(process.env.COMPUTER_USE_RUNTIME_PATH ?? 'dist/Cherry Computer Use.app')

async function startFixture(t, extraArgs = [], taskOptions) {
  const root = await mkdtemp(join(tmpdir(), 'cherry-sdk-desktop-'))
  let computer
  let fixture
  let fixtureExit
  async function stopFixture() {
    if (fixture && fixture.exitCode === null && fixture.signalCode === null) {
      fixture.kill('SIGTERM')
      if (!await Promise.race([fixtureExit.then(() => true), delay(3000).then(() => false)])) {
        fixture.kill('SIGKILL')
        await fixtureExit
      }
    }
  }
  t.after(async () => {
    // Close the automation owner before terminating its target.
    try { await computer?.close() } finally {
      await stopFixture()
      await rm(root, { recursive: true, force: true })
    }
  })
  computer = await ComputerUse.start({ runtimePath, taskOptions })
  const permissions = await computer.getPermissionStatus()
  assert.ok(permissions.permissions.every(permission => permission.status === 'granted'), JSON.stringify(permissions))
  const binary = join(root, `CherrySDKFixture${process.pid}`)
  const statePath = join(root, 'state.json')
  const commandPath = join(root, 'command.json')
  execFileSync('xcrun', ['swiftc', 'scripts/tests/fixtures/MacOSTextInputFixture.swift', '-o', binary], { stdio: 'pipe' })
  async function waitForState(predicate) {
    const deadline = Date.now() + 5000
    let state
    while (Date.now() < deadline) {
      try { state = JSON.parse(await readFile(statePath, 'utf8')) } catch {}
      if (state && predicate(state)) return state
      assert.equal(fixture.exitCode, null, 'fixture must remain running')
      await delay(30)
    }
    assert.fail(`Fixture state did not reach the expected result: ${JSON.stringify(state)}`)
  }
  async function launchFixture() {
    fixture = spawn(binary, [statePath, commandPath, ...extraArgs], { stdio: 'ignore' })
    fixtureExit = once(fixture, 'exit')
    await waitForState(state => state.windowID > 0)
    await writeFile(commandPath, JSON.stringify({ serial: 1, reset: true }))
    const initial = await waitForState(state => state.serial === 1)
    const app = await computer.resolveApp({ query: `CherrySDKFixture${process.pid}`, launch: false })
    return { initial, app }
  }
  async function restart() {
    await stopFixture()
    await rm(statePath)
    await rm(commandPath)
    return launchFixture()
  }
  const { initial, app } = await launchFixture()
  const session = await computer.openAppSession({ appId: app.id })
  const target = { appSessionId: session.id, windowId: String(initial.windowID), activation: 'never' }

  async function finish() {
    assert.equal((await computer.stopAppSession({ appSessionId: session.id })).cleanup, 'complete')
    await computer.close()
    assert.equal(fixture.exitCode, null, 'closing automation must leave the target app running')
  }
  return { computer, session, target, commandPath, waitForState, finish, root, restart }
}

test('macOS public SDK captures a native window and edits its text through the app agent', {
  skip: !enabled, timeout: 90000
}, async t => {
  const { computer, session, target, waitForState, finish, root } = await startFixture(t)
  const windows = await computer.getWindowInventory({ appSessionId: session.id })
  assert.ok(windows.windows.some(window => window.id === target.windowId))
  const ax = await computer.getAppState({ ...target, includeScreenshot: false })
  assert.equal(ax.window.id, target.windowId)
  assert.equal(ax.tree.status, 'available')
  assert.ok(ax.tree.elements.some(element => element.value === 'hello world'))
  assert.equal(ax.screenshot.status, 'unavailable')
  assert.equal(ax.screenshot.reason.code, 'CAPTURE_NOT_REQUESTED')

  const imagePaths = []
  for (const format of ['png', 'jpeg', 'webp']) {
    const snapshot = await computer.getAppState({ ...target, includeAX: false,
      screenshot: { format, maxDimension: 640, ...(format === 'jpeg' ? { jpegQuality: 0.8 } : {}) } })
    assert.equal(snapshot.tree.status, 'unavailable')
    assert.equal(snapshot.tree.reason.code, 'OBSERVATION_NOT_REQUESTED')
    assert.equal(snapshot.screenshot.status, 'available', JSON.stringify(snapshot.screenshot))
    const image = snapshot.screenshot.image
    assert.equal(image.mimeType, `image/${format}`)
    assert.ok(image.width > 0 && image.height > 0 && Math.max(image.width, image.height) <= 640)
    const path = join(root, `capture.${format}`)
    await writeFile(path, image.data)
    imagePaths.push(path)
    t.diagnostic(`${format}: ${image.width}x${image.height}, ${image.data.length} bytes`)
  }
  // Decode the returned bytes and reject blank captures, independently of the
  // SDK's MIME/dimension metadata and the fixture's accessibility content.
  const decoder = join(root, 'decode.swift')
  await writeFile(decoder, `
import AppKit
for path in CommandLine.arguments.dropFirst() {
    let data = try Data(contentsOf: URL(fileURLWithPath: path))
    guard let image = NSBitmapImageRep(data: data), image.pixelsWide > 0, image.pixelsHigh > 0 else {
        fatalError("Image cannot be decoded")
    }
    precondition(max(image.pixelsWide, image.pixelsHigh) <= 640, "Encoded image must respect maxDimension")
    var low = 1.0, high = 0.0
    for y in stride(from: 0, to: image.pixelsHigh, by: 3) {
        for x in stride(from: 0, to: image.pixelsWide, by: 3) {
            if let color = image.colorAt(x: x, y: y)?.usingColorSpace(.sRGB) {
                let value = (color.redComponent + color.greenComponent + color.blueComponent) / 3
                low = min(low, value); high = max(high, value)
            }
        }
    }
    precondition(high - low > 0.5, "Capture must contain text and background, not a blank image")
}
`)
  execFileSync('swift', [decoder, ...imagePaths])

  const query = await computer.query({ appSessionId: session.id, windowId: target.windowId,
    role: 'AXTextArea', text: 'Document input', exact: true })
  assert.equal(query.snapshot.tree.status, 'available')
  assert.equal(query.snapshot.tree.elements.length, 1)
  const element = query.snapshot.tree.elements[0]
  const selection = await computer.perform({ type: 'selectText', appSessionId: session.id, snapshotId: query.snapshot.id,
    elementId: element.id, text: 'world' }, { includeDelivery: true })
  assert.equal(selection.delivery, 'accessibility')
  await waitForState(state => state.view === 'hello world' && state.selection[0] === 6 && state.selection[1] === 5)
  const typed = await computer.perform({ type: 'typeText', appSessionId: session.id, snapshotId: query.snapshot.id,
    text: '跨Space🙂', keyMethod: 'skyKey' }, { includeDelivery: true })
  assert.equal(typed.delivery, 'skyKey')
  await waitForState(state => state.view === 'hello 跨Space🙂')
  const field = createLocator(computer, target, { role: 'AXTextArea', name: 'Document input' })
  const verified = await field.waitFor({ edit: { before: 'hello world', start: 6, end: 11, text: '跨Space🙂' } },
    { intervalMs: 50, maxSamples: 4 })
  assert.equal(verified.status, 'satisfied')
  await assert.rejects(computer.perform({ type: 'typeText', appSessionId: session.id, snapshotId: query.snapshot.id,
    text: 'stale', keyMethod: 'skyKey' }), { code: 'STALE_SNAPSHOT', effect: 'none' })
  assert.equal(selection.status, 'completed')
  assert.equal(typed.status, 'completed')
  t.diagnostic('query/selectText/skyKey: readback matched hello 跨Space🙂 and retired the earlier keyboard target')

  await finish()
})

test('macOS SDK directs input to one of two same-title windows and rejects the closed window', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer, session, target, commandPath, waitForState, finish } = await startFixture(t)
  await writeFile(commandPath, JSON.stringify({ serial: 2, target: 'other', sameTitle: true, text: 'other' }))
  const second = await waitForState(state => state.serial === 2 && state.otherWindowID > 0)
  const otherId = String(second.otherWindowID)
  const list = await computer.getWindowInventory({ appSessionId: session.id })
  assert.equal(list.complete, true)
  assert.deepEqual(await computer.listWindows({ appSessionId: session.id }), list.windows)
  const sameTitle = list.windows.filter(window => window.title === 'OCU Text Input Fixture')
  assert.deepEqual(new Set(sameTitle.map(window => window.id)), new Set([target.windowId, otherId]))
  const document = createLocator(computer, target, { role: 'AXTextArea' })
  const other = createLocator(computer, { appSessionId: session.id, windowId: otherId }, { role: 'AXTextField' })
  assert.equal((await other.verify({ value: 'other' })).status, 'satisfied')
  const edited = await document.act({ type: 'setValue', value: 'verified' })
  assert.equal(edited.delivery, 'accessibility')
  assert.equal(edited.assessment.outcome, 'confirmed')
  assert.equal((await document.waitFor({ value: 'verified' }, { maxSamples: 4 })).status, 'satisfied')
  assert.equal((await other.verify({ value: 'other' })).status, 'satisfied')
  await waitForState(state => state.view === 'verified')
  await writeFile(commandPath, JSON.stringify({ serial: 3, reset: true }))
  await waitForState(state => state.serial === 3 && state.otherWindowID === 0)
  await assert.rejects(other.act({ type: 'setValue', value: 'wrong' }), error => error.code === 'TARGET_UNAVAILABLE' && error.effect === 'none')
  assert.equal((await document.verify({ value: 'hello world' })).status, 'satisfied')
  t.diagnostic('same-title windows: selected document changed, second stayed intact, closed target rejected')
  await finish()
})

test('macOS SDK filters a search field by its child and pages a single snapshot', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer, session, target, commandPath, waitForState, finish } = await startFixture(t, ['--control-query'])
  const ax = await computer.getAppState({ ...target, includeScreenshot: false })
  const scope = { appSessionId: session.id, windowId: target.windowId }
  const selector = { role: 'AXTextField', hasAncestor: { role: 'AXWindow' }, hasDescendant: { role: 'AXButton', name: '搜索' } }
  const filtered = await computer.queryControls({ ...scope, selector })
  assert.equal(filtered.matchCount, 1)
  assert.deepEqual(filtered.incomplete, [])
  assert.equal(filtered.matches[0].name, 'Search input')
  // Independent AX reads can differ by a pixel during window animation. IDs belong to one snapshot.
  const control = ({ role, name, value, actions, secondaryActions }) => ({ role, name, value, actions, secondaryActions })
  const baseline = ax.tree.elements.filter(element => element.name === 'Search input')
  assert.deepEqual(filtered.matches.map(control), baseline.map(control))
  assert.ok(filtered.matches[0].bounds.width > 0 && filtered.matches[0].bounds.height > 0)
  assert.equal(filtered.inspected, ax.tree.elements.length)
  const bytes = value => Buffer.byteLength(JSON.stringify(value))
  t.diagnostic('AX-only result: ' + bytes(ax) + ' bytes, native control page: ' + bytes(filtered) + ' bytes')

  const fields = createLocator(computer, target, { role: 'AXTextField' })
  const first = await fields.find({ limit: 1 })
  assert.equal(first.matchCount, 2)
  assert.ok(first.nextCursor)
  const originalFields = ax.tree.elements.filter(element => element.role === 'AXTextField')
  assert.deepEqual(control(first.matches[0]), control(originalFields[0]))
  await writeFile(commandPath, JSON.stringify({ serial: 10, searchValue: 'changed', target: 'field', text: 'new' }))
  await waitForState(state => state.serial === 10 && state.search === 'changed')
  await assert.rejects(createLocator(computer, target, selector).find({ limit: 1, cursor: first.nextCursor }),
    { code: 'STALE_SNAPSHOT' })
  const secondPage = await fields.find({ limit: 1, cursor: first.nextCursor })
  assert.equal(first.snapshotId, secondPage.snapshotId)
  assert.notEqual(secondPage.matches[0].id, first.matches[0].id)
  assert.deepEqual(control(secondPage.matches[0]), control(originalFields[1]))
  assert.equal(secondPage.nextCursor, undefined)
  await assert.rejects(fields.find({ limit: 1, cursor: first.nextCursor }), { code: 'STALE_SNAPSHOT' })
  const fresh = await fields.find({ limit: 1 })
  await computer.getAppState({ ...target, includeScreenshot: false })
  await assert.rejects(fields.find({ limit: 1, cursor: fresh.nextCursor }), { code: 'STALE_SNAPSHOT' })
  await assert.rejects(fields.act({ type: 'setValue', value: 'ambiguous' }), { code: 'TARGET_UNAVAILABLE' })

  const search = createLocator(computer, target, selector)
  const editedSearch = await search.act({ type: 'setValue', value: 'cherry' })
  assert.equal(editedSearch.assessment.outcome, 'confirmed')
  await waitForState(state => state.search === 'cherry' && state.field === 'new')
  const truncated = createLocator(computer, { ...scope, maxTreeNodes: 1 }, selector)
  assert.equal((await truncated.verify({ exists: false })).status, 'unknown')
  await assert.rejects(truncated.act({ type: 'setValue', value: 'wrong' }), { code: 'TARGET_UNAVAILABLE' })
  const ambiguous = await fields.find({ limit: 1 })
  await assert.rejects(computer.perform({ type: 'setValue', appSessionId: session.id, snapshotId: ambiguous.snapshotId,
    elementId: ambiguous.matches[0].id, value: 'wrong' }), { code: 'STALE_SNAPSHOT', effect: 'none' })
  await assert.rejects(fields.find({ limit: 1, cursor: ambiguous.nextCursor }), { code: 'STALE_SNAPSHOT' })
  await writeFile(commandPath, JSON.stringify({ serial: 11, target: 'view' }))
  await waitForState(state => state.serial === 11 && state.search === 'cherry' && state.field === 'new')
  t.diagnostic('NSSearchField: exact descendant match, frozen continuation, fresh edit, no ambiguous input')
  await finish()
})

test('macOS SDK distinguishes field echo, applied filter and loaded results', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer, target, commandPath, waitForState, finish } = await startFixture(t, ['--control-query', '--submission'])
  const field = createLocator(computer, target, {
    role: 'AXTextField', hasDescendant: { role: 'AXButton', name: '搜索' }
  })
  const apply = createLocator(computer, target, { role: 'AXButton', name: 'Apply filter' })
  const commit = { selector: { name: 'Secondary input' }, acceptedValue: 'cherry' }
  const conditions = [
    { selector: commit.selector, expect: { value: commit.acceptedValue } },
    { selector: { name: 'Document input' }, expect: { value: 'ready' } }
  ]
  const edit = await field.act({ type: 'setValue', value: 'cherry' }, { commit })
  assert.deepEqual(edit.assessment, { outcome: 'confirmed', commit: 'unproven' })
  await waitForState(state => state.search === 'cherry' && state.field === 'untouched' && state.submissions === 0)
  const submit = await apply.act({ type: 'click' }, { commit })
  assert.equal(submit.delivery, 'accessibility')
  assert.equal(submit.assessment.commit, 'committed')
  await waitForState(state => state.field === 'cherry' && state.view === 'loading' && state.submissions === 1)
  assert.equal((await verifyWindow(computer, target, conditions)).status, 'unsatisfied')
  await writeFile(commandPath, JSON.stringify({ serial: 2, finishLoad: true }))
  const ready = await waitForWindow(computer, target, conditions, { intervalMs: 50, timeoutMs: 5000 })
  assert.equal(ready.status, 'satisfied')
  assert.ok(ready.samples >= 2)
  await waitForState(state => state.view === 'ready' && state.submissions === 1)
  t.diagnostic('One submit, separate application marker, stable result after loading')
  await finish()
})

test('macOS SDK reports targeted pointer delivery and a partial value write without retrying', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer, target, commandPath, waitForState, finish } = await startFixture(t)
  const document = createLocator(computer, target, { name: 'Document input', role: 'AXTextArea' })
  const pointer = await document.act({ type: 'click', button: 'middle' })
  assert.equal(pointer.delivery, 'appPost')
  await writeFile(commandPath, JSON.stringify({ serial: 2, valueMode: 'prefix' }))
  await waitForState(state => state.serial === 2 && state.valueWrites === 0)
  await assert.rejects(document.act({ type: 'setValue', value: '跨🙂Space' }), {
    code: 'PARTIAL_INPUT', effect: 'possible'
  })
  await waitForState(state => state.view === '跨🙂S' && state.valueWrites === 1)
  await assert.rejects(document.act({ type: 'setValue', value: 'again' }), { code: 'CLOSED' })
  await writeFile(commandPath, JSON.stringify({ serial: 3 }))
  await waitForState(state => state.serial === 3 && state.valueWrites === 1)
  await finish()
})

async function settledView(observer) {
  // Wait for the opening animation to settle before measuring a single field edit.
  let first = await observer.read()
  for (let i = 0; i < 10; i++) {
    await delay(80)
    const next = await observer.read()
    const settled = isDeepStrictEqual(next.elements, first.elements)
    first = next
    if (settled) return first
  }
  assert.fail('fixture geometry did not settle')
}

test('macOS incremental AX replays a focus change and field edit against the same native frame', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer, target, commandPath, waitForState, finish } = await startFixture(t, ['--control-query'])
  let frame
  const observer = createAXObserver({
    async getAppState(input, options) {
      frame = await computer.getAppState(input, options)
      assert.equal(frame.screenshot.status, 'unavailable')
      assert.equal(frame.tree.status, 'available')
      assert.equal(frame.tree.text, undefined)
      return frame
    }
  }, target)
  const focused = view => view.elements.find(element => element.id === view.focusedElementId)
  const first = await settledView(observer)
  assert.equal(first.kind, 'full')
  assert.deepEqual(first.incomplete, [])
  assert.equal(focused(first)?.name, 'Document input')
  await writeFile(commandPath, JSON.stringify({ serial: 2, target: 'field', text: '筛选🙂' }))
  await waitForState(state => state.serial === 2 && state.field === '筛选🙂')
  const check = await verifyWindow(computer, target, [
    { selector: { name: 'Secondary input' }, expect: { value: '筛选🙂' } }
  ])
  assert.equal(check.status, 'satisfied')
  const change = await observer.read({ since: first.revision })
  assert.equal(change.kind, 'delta', change.reason)
  const view = applyAXDelta(first, change)
  assert.notEqual(view.snapshotId, first.snapshotId)
  assert.notEqual(view.snapshotId, check.snapshotId)
  assert.equal(view.snapshotId, frame.id)
  assert.deepEqual(view.elements, frame.tree.elements)
  assert.equal(view.focusedElementId, frame.tree.focusedElementId)
  assert.equal(focused(view)?.name, 'Secondary input')
  assert.equal(focused(view)?.value, '筛选🙂')
  const bytes = value => Buffer.byteLength(JSON.stringify(value))
  t.diagnostic('Compact native snapshot: ' + bytes(frame) + ' bytes, full view: ' + bytes(view) +
    ' bytes, incremental update: ' + bytes(change) + ' bytes')
  const partial = await createAXObserver(computer, { ...target, maxTreeNodes: 1 }).read({ since: view.revision })
  assert.equal(partial.kind, 'full')
  assert.equal(partial.reason, 'incomplete')
  assert.ok(partial.incomplete.includes('nodes'))
  await finish()
})

test('macOS refuses a retained keyboard target after focus moves within the same window', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer, target, commandPath, waitForState, finish } = await startFixture(t)
  const state = await computer.getAppState({ ...target, includeScreenshot: false })
  const editor = state.tree.elements.find(e => e.name === 'Document input')
  const refs = { appSessionId: target.appSessionId, snapshotId: state.id }
  const selection = await computer.perform({ ...refs, type: 'selectText', elementId: editor.id, text: 'world' },
    { includeDelivery: true })
  await waitForState(s => s.selection[0] === 6 && s.selection[1] === 5)
  await writeFile(commandPath, JSON.stringify({ serial: 2, target: 'field', text: 'untouched', selection: [0, 9] }))
  await waitForState(s => s.serial === 2 && s.target === 'field')
  const input = { ...refs, type: 'typeText', keyMethod: 'skyKey', text: 'X' }
  await assert.rejects(computer.perform(input), { code: 'STALE_SNAPSHOT', effect: 'none' })
  assert.equal(selection.delivery, 'accessibility')
  await writeFile(commandPath, JSON.stringify({ serial: 3, target: 'view' }))
  await waitForState(s => s.serial === 3)
  await assert.rejects(computer.perform(input), { code: 'STALE_SNAPSHOT', effect: 'none' })
  const fresh = await computer.getAppState({ ...target, includeScreenshot: false })
  assert.equal(fresh.tree.elements.find(e => e.name === 'Secondary input').value, 'untouched')
  assert.equal(fresh.tree.elements.find(e => e.name === 'Document input').value, 'hello world')
  await finish()
})

test('macOS revision guard rejects drift, keeps the delta and dispatches once from a fresh view', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer, target, commandPath, waitForState, finish } = await startFixture(t)
  const observer = createAXObserver(computer, target)
  const editor = createLocator(computer, target, { name: 'Document input', role: 'AXTextArea' })
  const first = await settledView(observer)
  assert.deepEqual(first.incomplete, [])
  await writeFile(commandPath, JSON.stringify({ serial: 2, target: 'field', text: 'other' }))
  await waitForState(s => s.serial === 2 && s.field === 'other')
  const action = { type: 'setValue', value: 'verified' }
  await assert.rejects(editor.act(action, { ifRevision: { observer, revision: first.revision } }),
    { code: 'STALE_SNAPSHOT', effect: 'none' })
  const change = await observer.read({ since: first.revision })
  assert.equal(change.kind, 'delta', change.reason)
  const current = applyAXDelta(first, change)
  assert.equal(current.elements.find(e => e.name === 'Secondary input').value, 'other')
  assert.equal(current.elements.find(e => e.name === 'Document input').value, 'hello world')
  const receipt = await editor.act(action, { ifRevision: { observer, revision: current.revision } })
  assert.equal(receipt.assessment.outcome, 'confirmed')
  await waitForState(s => s.valueWrites === 1 && s.view === 'verified' && s.field === 'other')
  await assert.rejects(editor.act(action, { ifRevision: { observer, revision: current.revision } }),
    { code: 'STALE_SNAPSHOT', effect: 'none' })
  await writeFile(commandPath, JSON.stringify({ serial: 3 }))
  await waitForState(s => s.serial === 3 && s.valueWrites === 1)
  await finish()
})

test('macOS resizing invalidates screenshot coordinates before input', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer, target, commandPath, waitForState, finish } = await startFixture(t, ['--control-query', '--submission'])
  const state = await computer.getAppState(target)
  assert.equal(state.screenshot.status, 'available')
  const { x, y, width, height } = state.tree.elements.find(e => e.name === 'Apply filter').bounds
  await writeFile(commandPath, JSON.stringify({ serial: 2, resize: true }))
  await waitForState(s => s.serial === 2 && s.contentWidth === 620)
  await assert.rejects(computer.perform({ appSessionId: target.appSessionId, snapshotId: state.id,
    type: 'click', x: x + width / 2, y: y + height / 2 }), { code: 'STALE_SNAPSHOT', effect: 'none' })
  await writeFile(commandPath, JSON.stringify({ serial: 3 }))
  await waitForState(s => s.serial === 3 && s.submissions === 0)
  const apply = createLocator(computer, target, { role: 'AXButton', name: 'Apply filter' })
  assert.equal((await apply.act({ type: 'click' })).status, 'completed')
  await waitForState(s => s.submissions === 1)
  await finish()
})

test('macOS restarting the same app cannot transfer a pending input to the new process', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer, target, session, restart, waitForState, finish } = await startFixture(t)
  const state = await computer.getAppState({ ...target, includeScreenshot: false })
  const editor = state.tree.elements.find(e => e.name === 'Document input')
  const original = createLocator(computer, target, { name: 'Document input' })
  const { app, initial } = await restart()
  assert.notEqual(app.id, session.app.id)
  const fresh = await computer.openAppSession({ appId: app.id })
  assert.notEqual(fresh.id, session.id)
  await assert.rejects(computer.perform({ appSessionId: session.id, snapshotId: state.id, elementId: editor.id,
    type: 'setValue', value: 'wrong' }), { code: 'STALE_SNAPSHOT', effect: 'none' })
  await assert.rejects(original.act({ type: 'setValue', value: 'wrong' }), { code: 'TARGET_UNAVAILABLE', effect: 'none' })
  const current = createLocator(computer, { appSessionId: fresh.id, windowId: String(initial.windowID) },
    { name: 'Document input' })
  assert.equal((await current.verify({ value: 'hello world' })).status, 'satisfied')
  await current.act({ type: 'setValue', value: 'fresh' })
  await waitForState(s => s.valueWrites === 1 && s.view === 'fresh')
  assert.equal((await computer.stopAppSession({ appSessionId: fresh.id })).cleanup, 'complete')
  await finish()
})

for (const interrupt of ['abort', 'stop', 'host input', 'native pointer']) {
  test(`macOS ${interrupt} interrupts skyKey after its first visible characters`, {
    skip: !enabled, timeout: 60000
  }, async t => {
    const { computer: raw, target, commandPath, waitForState, finish } = await startFixture(t, [],
      interrupt === 'native pointer' ? { pointerActivity: true } : undefined)
    const coordinator = createDesktopCoordinator()
    const computer = interrupt === 'host input' ? await coordinator.attach(raw) : raw
    const state = await computer.getAppState({ ...target, includeScreenshot: false })
    const controller = new AbortController()
    const text = 'x'.repeat(80)
    const pending = computer.perform({
      type: 'typeText', appSessionId: target.appSessionId, snapshotId: state.id, keyMethod: 'skyKey', text
    }, { signal: controller.signal }).catch(error => error)
    await waitForState(s => s.view.includes('x'))
    if (interrupt === 'abort') {
      controller.abort()
    } else if (interrupt === 'native pointer') {
      await writeFile(commandPath, JSON.stringify({ serial: 2, localClick: true }))
    } else if (interrupt === 'host input') {
      coordinator.reportExternalInput(computer, target)
    } else {
      const queued = computer.getAppState({ ...target, includeScreenshot: false })
      const stopped = computer.stopAppSession({ appSessionId: target.appSessionId })
      await assert.rejects(queued, { code: 'APP_SESSION_STOPPED', effect: 'none' })
      assert.equal((await stopped).cleanup, 'complete')
    }
    const result = await pending
    assert.equal(result.code, 'CANCELLED')
    assert.equal(result.effect, 'possible')
    await delay(100)
    const partial = await waitForState(s => s.view.includes('x'))
    assert.ok(!partial.view.includes(text))
    const code = interrupt === 'stop' ? 'APP_SESSION_STOPPED' : 'CLOSED'
    await assert.rejects(computer.getAppState({ ...target, includeScreenshot: false }), { code })
    if (interrupt === 'stop') {
      await computer.resolveApp({ query: `CherrySDKFixture${process.pid}`, launch: false })
    }
    await delay(100)
    assert.equal((await waitForState(() => true)).view, partial.view)
    await finish()
  })
}

for (const keyMethod of ['auto', 'skyKey']) {
  test(`macOS ${keyMethod} stops typing when the target redirects focus during one action`, {
    skip: !enabled, timeout: 60000
  }, async t => {
    const { computer, target, waitForState, finish } = await startFixture(t, ['--redirect-after-input'])
    const state = await computer.getAppState({ ...target, includeScreenshot: false })
    const result = await computer.perform({
      type: 'typeText', appSessionId: target.appSessionId, snapshotId: state.id, keyMethod, text: 'x-remainder'
    }).catch(error => error)
    const after = await waitForState(s => s.view.includes('x'))
    assert.equal(after.field, 'untouched')
    assert.equal(result.code, 'STALE_SNAPSHOT')
    assert.equal(result.effect, 'possible')
    await finish()
  })
}

test('macOS another controller invalidates a snapshot even when the field value stays identical', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer: first, target, session, waitForState, finish } = await startFixture(t)
  const coordinator = createDesktopCoordinator()
  const computer = await coordinator.attach(first)
  const second = await ComputerUse.start({ runtimePath })
  t.after(() => second.close())
  const other = await coordinator.attach(second)
  const app = await other.resolveApp({ query: `CherrySDKFixture${process.pid}`, launch: false })
  assert.equal(app.id, session.app.id)
  const peer = await other.openAppSession({ appId: app.id })
  assert.notEqual(peer.id, session.id)
  const window = { appSessionId: target.appSessionId, windowId: target.windowId }
  const observer = createAXObserver(computer, window)
  const initial = await observer.read()
  const current = await computer.getAppState({ ...window, includeScreenshot: false })
  const editor = current.tree.elements.find(e => e.name === 'Document input')
  const peerTarget = { ...window, appSessionId: peer.id }
  const field = createLocator(other, peerTarget, { name: 'Document input' })
  await field.act({ type: 'setValue', value: 'hello world' })
  await waitForState(s => s.valueWrites === 1 && s.view === 'hello world')
  await assert.rejects(computer.perform({ type: 'setValue', snapshotId: current.id, appSessionId: session.id,
    elementId: editor.id, value: 'stale write' }), { code: 'STALE_SNAPSHOT', effect: 'none' })
  const notice = await computer.getWindowActivity(window)
  assert.equal(notice.source, 'otherController')
  assert.equal(notice.windowId, target.windowId)
  assert.deepEqual(await other.getWindowActivity(peerTarget), { status: 'unknown', windowId: target.windowId })
  const original = createLocator(computer, window, { name: 'Document input' })
  await assert.rejects(original.act({ type: 'setValue', value: 'wrong' }, {
    ifRevision: { observer, revision: initial.revision }
  }), { code: 'STALE_SNAPSHOT', effect: 'none' })
  const refreshed = await observer.read({ since: initial.revision })
  assert.equal(refreshed.kind, 'full')
  assert.notEqual(refreshed.revision, initial.revision)
  assert.equal((await computer.getWindowActivity(window)).status, 'unknown')
  await original.act({ type: 'setValue', value: 'verified' }, { ifRevision: { observer, revision: refreshed.revision } })
  await waitForState(s => s.valueWrites === 2 && s.view === 'verified')
  assert.equal((await other.getWindowActivity(peerTarget)).source, 'otherController')
  await computer.stopAppSession({ appSessionId: session.id })
  await assert.rejects(computer.getWindowActivity(window), { code: 'APP_SESSION_STOPPED' })
  await finish()
})

test('macOS input gap admits a background read and one guarded AX edit', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer, target, waitForState, finish } = await startFixture(t, [], {
    inputGap: { quietMs: 100, maxWaitMs: 2000 }
  })
  const state = await computer.getAppState({ ...target, includeScreenshot: false })
  const editor = state.tree.elements.find(e => e.name === 'Document input')
  assert.ok(editor)
  await computer.perform({ appSessionId: target.appSessionId, snapshotId: state.id,
    type: 'setValue', elementId: editor.id, value: 'guarded' }, { includeDelivery: true })
  await waitForState(s => s.valueWrites === 1 && s.view === 'guarded')
  await finish()
})

test('macOS process-scoped pointer activity retires stale references without changing AX text', {
  skip: !enabled, timeout: 60000
}, async t => {
  const { computer, target, commandPath, waitForState, finish } = await startFixture(t, [], { pointerActivity: true })
  const member = await createDesktopCoordinator().attach(computer)
  const observer = createAXObserver(member, target)
  const base = await observer.read()
  const editor = base.elements.find(e => e.name === 'Document input')
  assert.ok(editor)
  assert.equal((await member.getWindowActivity(target)).status, 'unknown')
  await writeFile(commandPath, JSON.stringify({ serial: 2, localClick: true }))
  await waitForState(s => s.serial === 2)
  const deadline = Date.now() + 3000
  let notice
  do {
    notice = await member.getWindowActivity(target)
    if (notice.status === 'observed') break
    await delay(50)
  } while (Date.now() < deadline)
  assert.equal(notice.source, 'externalInput')
  assert.deepEqual(await member.getWindowActivity(target), notice)
  const action = { type: 'setValue', appSessionId: target.appSessionId, snapshotId: base.snapshotId,
    elementId: editor.id, value: 'unexpected' }
  // Check the native barrier independently of the coordinating client.
  await assert.rejects(computer.perform(action), { code: 'STALE_SNAPSHOT', effect: 'none' })
  const fresh = await observer.read({ since: base.revision })
  assert.equal(fresh.kind, 'full')
  assert.notEqual(fresh.revision, base.revision)
  assert.equal((await member.getWindowActivity(target)).status, 'unknown')
  await member.perform({ ...action, snapshotId: fresh.snapshotId,
    elementId: fresh.elements.find(e => e.name === 'Document input').id, value: 'verified' })
  await waitForState(s => s.valueWrites === 1 && s.view === 'verified')
  await finish()
})
