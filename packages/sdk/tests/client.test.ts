import assert from 'node:assert/strict'
import { spawn, type ChildProcessWithoutNullStreams } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { chmod, mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setImmediate, setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { test, type TestContext } from 'node:test'
import { ComputerUse, connectClient } from '../src/computer-use.js'
import { createDesktopCoordinator } from '../src/desktop-coordinator.js'
import { createAXObserver } from '../src/ax-observer.js'
import { createLocator } from '../src/locator.js'
import { RuntimeConnection } from '../src/connection.js'
import { ComputerUseError } from '../src/errors.js'
import type { Action, ErrorCode } from '../src/generated/protocol.js'

const fixture = new URL('./fixtures/runtime.mjs', import.meta.url)

function launch(t: TestContext, mode = 'normal') {
  const sessionId = randomUUID()
  const testPipes = mode === 'eof' || mode === 'write-failure'
  const spawned = spawn(
    process.execPath,
    [fileURLToPath(fixture), sessionId, mode, ...(testPipes ? ['--test-pipes'] : [])],
    {
      stdio: testPipes
        ? ['ignore', 'ignore', 'pipe', 'ipc', 'pipe', 'pipe']
        : ['pipe', 'pipe', 'pipe', 'ipc']
    }
  )
  const child = (testPipes
    ? Object.assign(spawned, { stdin: spawned.stdio.at(4), stdout: spawned.stdio.at(5) })
    : spawned) as ChildProcessWithoutNullStreams
  const connection = new RuntimeConnection(child, sessionId)
  t.after(async () => {
    await connection.close().catch(() => {})
    assert.notEqual(child.exitCode === null && child.signalCode === null, true)
  })
  return { child, connection, sessionId }
}

async function start(t: TestContext, mode = 'normal') {
  const runtime = launch(t, mode)
  const client = await connectClient(runtime.connection, runtime.sessionId)
  await client.openAppSession({ appId: 'app' })
  return { ...runtime, client }
}

const hasCode = (code: ErrorCode, effect?: string) => (error: unknown) => {
  assert.ok(error instanceof ComputerUseError)
  assert.equal(error.code, code)
  if (effect !== undefined) assert.equal(error.effect, effect)
  return true
}

test('AX-only observations preserve elements without treating skipped capture as permission failure', async (t) => {
  const { client } = await start(t)
  const state = await client.getAppState({ appSessionId: 'control', includeScreenshot: false })
  assert.equal(state.tree.status, 'available')
  assert.deepEqual(state.screenshot, { status: 'unavailable', reason: { code: 'CAPTURE_NOT_REQUESTED', message: 'Screenshot was not requested' } })
  const complete = await client.getAppState({ appSessionId: 'control' })
  assert.equal(complete.screenshot.status, 'available')
})

test('listed window IDs can select an observation within the same app session', async (t) => {
  const { client } = await start(t)
  const appSessionId = 'control'
  const windows = await client.listWindows({ appSessionId })
  assert.equal(windows.length, 2)
  const selected = windows[1]!
  assert.deepEqual((await client.getAppState({ appSessionId, windowId: selected.id })).window, selected)
  await assert.rejects(client.getAppState({ appSessionId, windowId: 'closed' }), hasCode('TARGET_UNAVAILABLE', 'none'))
  await assert.rejects(client.listWindows({ appSessionId: '' }), hasCode('INVALID_ARGUMENT'))
})

test('app sessions expose native stop state and stopped calls cannot execute', async (t) => {
  const { client } = await start(t)
  const session = await client.openAppSession({ appId: 'app' })
  const snapshot = await client.getAppState({ appSessionId: session.id })
  assert.equal(snapshot.appSessionId, session.id)
  assert.equal((await client.listAppSessions())[0]?.status, 'active')
  assert.deepEqual(await client.stopAppSession({ appSessionId: session.id }), {
    appSessionId: session.id, status: 'stopped', cleanup: 'complete'
  })
  assert.equal((await client.listAppSessions())[0]?.status, 'stopped')
  await assert.rejects(client.act({ type: 'click', appSessionId: session.id, snapshotId: snapshot.id, elementId: 'button' }), hasCode('APP_SESSION_STOPPED', 'none'))
  assert.equal((await client.listApps())[0]?.name, 'clicks:0')
})

test('perform confirms the owned action without requiring a post-action observation', async (t) => {
  const { client } = await start(t, 'capture-failure')
  assert.deepEqual(await client.resolveApp({ query: 'Counter' }), { id: 'app', name: 'Counter' })
  const snapshot = await client.getAppState({ appSessionId: 'control' })
  const action: Action = { type: 'click', appSessionId: 'control', snapshotId: snapshot.id, elementId: 'button' }
  assert.deepEqual(await client.perform(action), { status: 'completed', appSessionId: 'control' })
  assert.equal((await client.listApps())[0]?.name, 'clicks:1')
  await assert.rejects(client.perform(action), hasCode('STALE_SNAPSHOT'))
  assert.equal((await client.listApps())[0]?.name, 'clicks:1')
})

test('perform rejects a completed receipt for another app session', async (t) => {
  const { client } = await start(t, 'foreign-perform')
  const state = await client.getAppState({ appSessionId: 'control' })
  await assert.rejects(client.perform({ type: 'click', appSessionId: 'control', snapshotId: state.id, elementId: 'button' }), hasCode('PROTOCOL_ERROR'))
  await assert.rejects(client.listApps(), hasCode('CLOSED'))
})

test('an app stop acknowledgement for another app fails the connection', async (t) => {
  const { client } = await start(t, 'wrong-app-stop')
  await assert.rejects(client.stopAppSession({ appSessionId: 'control' }), hasCode('PROTOCOL_ERROR'))
  await assert.rejects(client.listApps(), hasCode('CLOSED'))
})

test('a snapshot for another app session is rejected before the host can use it', async (t) => {
  const { client } = await start(t, 'foreign-snapshot')
  await assert.rejects(client.getAppState({ appSessionId: 'control' }), hasCode('PROTOCOL_ERROR'))
  await assert.rejects(client.listApps(), hasCode('CLOSED'))
})

test('unconfirmed app cleanup disables further calls and preserves cleanup failure', async (t) => {
  const { client } = await start(t, 'stop-failure')
  await assert.rejects(client.stopAppSession({ appSessionId: 'control' }), error => {
    assert.ok(error instanceof ComputerUseError)
    assert.equal(error.code, 'CLEANUP_FAILED')
    assert.equal(error.cleanup, 'unconfirmed')
    assert.equal(error.effect, 'possible')
    return true
  })
  await assert.rejects(client.listApps(), hasCode('CLOSED'))
})

test('observations and actions preserve structured Unicode data and decoded images over fragmented frames', async (t) => {
  const { client } = await start(t)
  const [apps, permissions, capabilities, snapshot] = await Promise.all([
    client.listApps(),
    client.getPermissionStatus(),
    client.getCapabilities(),
    client.getAppState({ appSessionId: 'control' })
  ])
  assert.equal(apps[0]?.id, 'app')
  assert.deepEqual(permissions, { permissions: [] })
  assert.equal(capabilities.capabilities[0]?.name, 'click')
  assert.equal(snapshot.app.name, '测试 🙂')
  assert.equal(snapshot.screenshot.status, 'available')
  if (snapshot.screenshot.status !== 'available')
    assert.fail('Expected screenshot')
  assert.ok(snapshot.screenshot.image.data instanceof Uint8Array)
  assert.deepEqual(
    [...snapshot.screenshot.image.data.subarray(0, 8)],
    [137, 80, 78, 71, 13, 10, 26, 10]
  )
  assert.equal('dataBase64' in snapshot.screenshot.image, false)
  const result = await client.act({
    type: 'click', appSessionId: 'control',
    snapshotId: snapshot.id,
    elementId: 'button'
  })
  assert.equal(result.observation.status, 'available')
  if (result.observation.status !== 'available')
    assert.fail('Expected updated observation')
  assert.notEqual(result.observation.snapshot.id, snapshot.id)
  assert.deepEqual(await client.listApps(), [{ id: 'app', name: 'clicks:1' }])
})

test('permission onboarding survives the ordinary 30-second deadline and returns observed state on dismissal', { timeout: 40_000 }, async (t) => {
  const { client, child } = await start(t, 'permission-wait')
  const opened = once(child, 'message')
  const request = client.requestPermissions({ ids: ['screenRecording'] })
  let settled = false
  void request.then(() => { settled = true }, () => { settled = true })
  assert.equal((await opened)[0], 'permission-opened')
  await delay(31_000)
  assert.equal(settled, false)
  child.send('dismiss')
  assert.deepEqual(await request, {
    permissions: [{ id: 'screenRecording', label: 'screenRecording', status: 'unknown', interaction: 'systemSettings' }]
  })
})

for (const reason of ['abort', 'timeout'] as const) {
  test(`permission ${reason} waits for onboarding cleanup`, async (t) => {
    const { client, child } = await start(t, 'permission-wait')
    const controller = new AbortController()
    const opened = once(child, 'message')
    const request = client.requestPermissions({ ids: ['accessibility'] }, {
      signal: controller.signal,
      ...(reason === 'timeout' ? { timeoutMs: 250 } : {})
    })
    const rejection = assert.rejects(request, hasCode(reason === 'timeout' ? 'TIMEOUT' : 'CANCELLED', 'possible'))
    let settled = false
    void request.then(() => { settled = true }, () => { settled = true })
    assert.equal((await opened)[0], 'permission-opened')
    const cancelled = once(child, 'message')
    if (reason === 'abort') controller.abort()
    assert.equal((await cancelled)[0], 'permission-cancelled')
    await setImmediate()
    assert.equal(settled, false)
    child.send('window-closed')
    await rejection
    assert.equal((await client.listApps())[0]?.name, 'clicks:0')
  })
}

test('invalid actions are rejected before dispatch and the client remains usable', async (t) => {
  const { client } = await start(t)
  const snapshot = await client.getAppState({ appSessionId: 'control' })
  for (const params of [
    { type: 'click', appSessionId: 'control', snapshotId: snapshot.id, elementId: 'button', x: 1, y: 1 },
    { type: 'click', appSessionId: 'control', snapshotId: snapshot.id, x: NaN, y: 1 },
    { type: 'click', appSessionId: 'control', snapshotId: snapshot.id, x: 1 },
    { type: 'setValue', appSessionId: 'control', snapshotId: snapshot.id, elementId: 'button' }
  ])
    await assert.rejects(
      client.act(params as Action),
      hasCode('INVALID_ARGUMENT', 'none')
    )
  await assert.rejects(
    client.listApps({ timeoutMs: 0 }),
    hasCode('INVALID_ARGUMENT')
  )
  assert.deepEqual(await client.listApps(), [{ id: 'app', name: 'clicks:0' }])
})

test('stale and cross-client snapshot errors are preserved without retrying', async (t) => {
  const first = await start(t)
  const second = await start(t)
  const old = await first.client.getAppState({ appSessionId: 'control' })
  await first.client.getAppState({ appSessionId: 'control' })
  const action: Action = {
    type: 'click', appSessionId: 'control',
    snapshotId: old.id,
    elementId: 'button'
  }
  await assert.rejects(
    first.client.act(action),
    hasCode('STALE_SNAPSHOT', 'none')
  )
  await assert.rejects(
    second.client.act(action),
    hasCode('STALE_SNAPSHOT', 'none')
  )
  assert.equal((await first.client.listApps())[0]?.name, 'clicks:0')
  assert.equal((await second.client.listApps())[0]?.name, 'clicks:0')
})

test('post-action capture failure is returned as a completed action and never retried', async (t) => {
  const { client } = await start(t, 'capture-failure')
  const snapshot = await client.getAppState({ appSessionId: 'control' })
  const result = await client.act({
    type: 'click', appSessionId: 'control',
    snapshotId: snapshot.id,
    elementId: 'button'
  })
  assert.deepEqual(result, {
    status: 'completed',
    observation: {
      status: 'unavailable',
      reason: { code: 'CAPTURE_FAILED', message: 'Screenshot failed' }
    }
  })
  assert.equal((await client.listApps())[0]?.name, 'clicks:1')
})

test('remote action errors retain confirmed effects', async (t) => {
  const { client } = await start(t, 'error-after-effect')
  const snapshot = await client.getAppState({ appSessionId: 'control' })
  await assert.rejects(
    client.act({ type: 'click', appSessionId: 'control', snapshotId: snapshot.id, elementId: 'button' }),
    hasCode('CAPTURE_FAILED', 'applied')
  )
  assert.equal((await client.listApps())[0]?.name, 'clicks:1')
})

for (const reason of ['abort', 'timeout', 'close'] as const) {
  test(`${reason} waits for native cancellation acknowledgement`, async (t) => {
    const { client, child } = await start(t, 'cancel')
    const snapshot = await client.getAppState({ appSessionId: 'control' })
    const controller = new AbortController()
    const begun = once(child, 'message')
    const action = client.act(
      { type: 'click', appSessionId: 'control', snapshotId: snapshot.id, elementId: 'button' },
      {
        signal: controller.signal,
        timeoutMs: reason === 'timeout' ? 250 : 5_000
      }
    )
    const rejection = assert.rejects(
      action,
      hasCode(reason === 'timeout' ? 'TIMEOUT' : 'CANCELLED', 'none')
    )
    let settled = false
    void action.then(
      () => {
        settled = true
      },
      () => {
        settled = true
      }
    )
    assert.equal((await begun)[0], 'action-started')
    const cancelled = once(child, 'message')
    const closing = reason === 'close' ? client.close() : undefined
    if (reason === 'abort') controller.abort()
    assert.equal((await cancelled)[0], 'cancel-received')
    await setImmediate()
    assert.equal(settled, false)
    child.send('confirm-cancel')
    await rejection
    if (closing) await closing
    else assert.equal((await client.listApps())[0]?.name, 'clicks:0')
  })
}

for (const reason of ['abort', 'timeout'] as const) {
  test(`a native cleanup failure takes precedence over ${reason}`, async (t) => {
    const { client, child } = await start(t, 'cancel-cleanup-failure')
    const snapshot = await client.getAppState({ appSessionId: 'control' })
    const controller = new AbortController()
    const begun = once(child, 'message')
    const action = client.act(
      { type: 'click', appSessionId: 'control', snapshotId: snapshot.id, elementId: 'button' },
      { signal: controller.signal, timeoutMs: reason === 'timeout' ? 250 : 5000 }
    )
    await begun
    if (reason === 'abort') controller.abort()
    await assert.rejects(action, { code: 'CLEANUP_FAILED', effect: 'possible', cleanup: 'unconfirmed' })
    await assert.rejects(client.listApps(), hasCode('CLOSED'))
    await assert.rejects(client.close(), hasCode('CLEANUP_FAILED'))
  })
}

test('a pre-aborted action never reaches the runtime', async (t) => {
  const { client } = await start(t)
  const snapshot = await client.getAppState({ appSessionId: 'control' })
  await assert.rejects(
    client.act(
      { type: 'click', appSessionId: 'control', snapshotId: snapshot.id, elementId: 'button' },
      { signal: AbortSignal.abort() }
    ),
    hasCode('CANCELLED', 'none')
  )
  assert.equal((await client.listApps())[0]?.name, 'clicks:0')
})

test('native completion can win a cancellation race without replay', async (t) => {
  const { client, child } = await start(t, 'late-completion')
  const snapshot = await client.getAppState({ appSessionId: 'control' })
  const controller = new AbortController()
  const begun = once(child, 'message')
  const action = client.act(
    { type: 'click', appSessionId: 'control', snapshotId: snapshot.id, elementId: 'button' },
    { signal: controller.signal }
  )
  await begun
  controller.abort()
  assert.equal((await action).status, 'completed')
  assert.equal((await client.listApps())[0]?.name, 'clicks:1')
})

test('unacknowledged cancellation disables the client and reports uncertain effects', async (t) => {
  const { client, child } = await start(t, 'ignore-cancel')
  const snapshot = await client.getAppState({ appSessionId: 'control' })
  const controller = new AbortController()
  const begun = once(child, 'message')
  const action = client.act(
    { type: 'click', appSessionId: 'control', snapshotId: snapshot.id, elementId: 'button' },
    { signal: controller.signal }
  )
  const rejection = assert.rejects(action, hasCode('CANCELLED', 'possible'))
  await begun
  controller.abort()
  await rejection
  await assert.rejects(client.listApps(), hasCode('CLOSED'))
  await assert.rejects(client.close(), hasCode('CLEANUP_FAILED'))
  assert.ok(child.exitCode !== null || child.signalCode !== null)
})

for (const mode of [
  'mismatch',
  'wrong-owner',
  'bootstrap-exit',
  'bootstrap-hang'
]) {
  test(`startup cleans up after ${mode}`, async (t) => {
    const { child, connection, sessionId } = launch(t, mode)
    await assert.rejects(
      connectClient(connection, sessionId, { timeoutMs: mode === 'bootstrap-hang' ? 250 : 5_000 }),
      hasCode(
        mode === 'bootstrap-exit'
          ? 'RUNTIME_EXITED'
          : mode === 'bootstrap-hang'
            ? 'TIMEOUT'
            : 'PROTOCOL_MISMATCH'
      )
    )
    assert.ok(child.exitCode !== null || child.signalCode !== null)
  })
}

for (const mode of ['null-envelope', 'ambiguous-envelope', 'exit', 'eof']) {
  test(`${mode} response closes the client and releases its process`, async (t) => {
    const { client, child } = await start(t, mode)
    await assert.rejects(
      client.getAppState({ appSessionId: 'control' }),
      hasCode(mode === 'exit' || mode === 'eof' ? 'RUNTIME_EXITED' : 'PROTOCOL_ERROR')
    )
    await assert.rejects(client.close(), hasCode('CLEANUP_FAILED'))
    assert.ok(child.exitCode !== null || child.signalCode !== null)
  })
}

// A response whose shape is wrong must not poison the connection: failing it would dispose the pipes,
// make the graceful shutdown impossible and leave the owner stuck on "cleanup unconfirmed".
test('a malformed result rejects only that request and still closes cleanly', async (t) => {
  const { client, child, connection } = await start(t, 'malformed')
  await assert.rejects(
    client.getAppState({ appSessionId: 'control' }),
    hasCode('PROTOCOL_ERROR')
  )
  // The session stays usable, so the caller can recover with a fresh observation.
  assert.equal((await client.listApps())[0]?.name, 'clicks:0')
  const closed = new Promise((resolve) => connection.onClosed(resolve))
  await client.close()
  assert.deepEqual(await closed, { cleanup: 'complete' })
  assert.ok(child.exitCode !== null || child.signalCode !== null)
})

test('a broken input pipe rejects an in-flight write without an unhandled rejection', async (t) => {
  const { client, child } = await start(t, 'write-failure')
  const inputClosed = once(child, 'message')
  const snapshot = await client.getAppState({ appSessionId: 'control' })
  child.send('close-input')
  assert.equal((await inputClosed)[0], 'input-closed')
  await assert.rejects(
    client.act({
      type: 'typeText', appSessionId: 'control',
      snapshotId: snapshot.id,
      text: 'x'.repeat(100_000)
    }),
    hasCode('PROTOCOL_ERROR', 'possible')
  )
  await assert.rejects(client.close(), hasCode('CLEANUP_FAILED'))
})

test(
  'a blocked write cannot keep cancellation and process cleanup pending indefinitely',
  { timeout: 10_000 },
  async (t) => {
    const { client, child } = await start(t, 'backpressure')
    const inputBlocked = once(child, 'message')
    const snapshot = await client.getAppState({ appSessionId: 'control' })
    child.send('pause-input')
    await inputBlocked
    await assert.rejects(
      client.act(
        {
          type: 'typeText', appSessionId: 'control',
          snapshotId: snapshot.id,
          text: 'x'.repeat(8_000_000)
        },
        { timeoutMs: 100 }
      ),
      hasCode('TIMEOUT', 'possible')
    )
    await assert.rejects(client.close(), hasCode('CLEANUP_FAILED'))
    assert.ok(child.exitCode !== null || child.signalCode !== null)
  }
)

test('close is idempotent, reports confirmed cleanup, and leaves another client running', async (t) => {
  const first = await start(t)
  const second = await start(t)
  let removedCalled = false
  first.client.onClosed(() => {
    removedCalled = true
  })()
  const event = Promise.withResolvers<unknown>()
  first.client.onClosed(event.resolve)
  const closing = first.client.close()
  assert.equal(first.client.close(), closing)
  await closing
  assert.deepEqual(await event.promise, { cleanup: 'complete' })
  assert.equal(removedCalled, false)
  assert.equal(first.child.exitCode, 0)
  assert.equal((await second.client.listApps())[0]?.id, 'app')
  await assert.rejects(first.client.listApps(), hasCode('CLOSED'))
})

for (const mode of ['shutdown-hang', 'wrong-shutdown-owner', 'shutdown-nonzero', 'shutdown-signal']) {
  test(`${mode} cannot be reported as successful cleanup`, { skip: mode === 'shutdown-signal' && process.platform === 'win32' }, async (t) => {
    const { client, child } = await start(t, mode)
    await assert.rejects(client.close(), (error: unknown) => {
      assert.ok(hasCode('CLEANUP_FAILED')(error))
      if (mode === 'shutdown-nonzero' || mode === 'shutdown-signal') {
        assert.ok(error instanceof ComputerUseError)
        assert.ok(error.cause instanceof ComputerUseError)
        assert.equal(error.cause.code, 'RUNTIME_EXITED')
        assert.match(error.cause.message, mode === 'shutdown-nonzero'
          ? /code: 3, signal: none/
          : /code: null, signal: SIGTERM/)
      }
      return true
    })
    assert.ok(child.exitCode !== null || child.signalCode !== null)
  })
}

test('spawn failure is surfaced without leaving an unusable connection alive', async (t) => {
  const sessionId = randomUUID()
  const child = spawn(join(tmpdir(), `missing-${sessionId}`), [], {
    stdio: 'pipe'
  })
  const connection = new RuntimeConnection(child, sessionId)
  t.after(() => connection.close().catch(() => {}))
  await assert.rejects(
    connectClient(connection, sessionId),
    hasCode('RUNTIME_START_FAILED')
  )
})

test('public start checks cancellation before runtime discovery', async () => {
  await assert.rejects(
    ComputerUse.start({}, { signal: AbortSignal.abort() }),
    hasCode('CANCELLED')
  )
  await assert.rejects(
    ComputerUse.start({ runtimePath: '' }),
    hasCode('INVALID_ARGUMENT')
  )
  await assert.rejects(
    ComputerUse.start({ runtimePath: join(tmpdir(), randomUUID()) }),
    hasCode('RUNTIME_NOT_FOUND')
  )
})

test(
  'public start launches an explicit path containing spaces with the private session arguments',
  { skip: process.platform === 'win32' },
  async (t) => {
    const directory = await mkdtemp(join(tmpdir(), 'computer use '))
    t.after(() => rm(directory, { recursive: true, force: true }))
    const runtimePath =
      process.platform === 'darwin'
        ? join(directory, 'Test.app')
        : join(directory, 'test runtime')
    const executable =
      process.platform === 'darwin'
        ? join(runtimePath, 'Contents', 'MacOS', 'OpenComputerUse')
        : runtimePath
    await mkdir(join(executable, '..'), { recursive: true })
    await writeFile(
      executable,
      `#!${process.execPath}\nimport(${JSON.stringify(fixture.href)})\n`
    )
    await chmod(executable, 0o755)
    const client = await ComputerUse.start({ runtimePath })
    t.after(() => client.close())
    assert.equal((await client.listApps())[0]?.id, 'app')
    await client.close()
  }
)


test('app icons use an independent validated request without opening app control', async (t) => {
  const runtime = launch(t)
  const client = await connectClient(runtime.connection, runtime.sessionId)
  assert.deepEqual(await client.getAppIcon({ identity: 'finder' }), {
    status: 'available', icon: { mimeType: 'image/png', dataBase64: 'aWNvbg==' }
  })
  assert.deepEqual(await client.getAppIcon({ identity: 'missing' }), { status: 'unavailable' })
  await assert.rejects(client.getAppIcon({ identity: '' }), hasCode('INVALID_ARGUMENT'))
  await assert.rejects(client.getAppIcon({ identity: 'oversized' }), hasCode('PROTOCOL_ERROR'))
})


test('query carries an owned snapshot and invalidates the preceding action reference', async (t) => {
  const { client } = await start(t)
  const old = await client.getAppState({ appSessionId: 'control' })
  const result = await client.query({ appSessionId: 'control', text: '按钮', exact: true, maxNodes: 20 })
  assert.equal(result.snapshot.appSessionId, 'control')
  assert.equal(result.snapshot.tree.status, 'available')
  assert.equal(result.snapshot.screenshot.status, 'unavailable')
  assert.equal(result.stopReason, 'complete')
  await assert.rejects(client.perform({ type: 'click', appSessionId: 'control', snapshotId: old.id, elementId: 'button' }), hasCode('STALE_SNAPSHOT'))
  await client.perform({ type: 'click', appSessionId: 'control', snapshotId: result.snapshot.id, elementId: 'button' })
})

test('query rejects a response owned by another app session', async (t) => {
  const { client } = await start(t, 'foreign-snapshot')
  await assert.rejects(client.query({ appSessionId: 'control', text: '按钮' }), hasCode('PROTOCOL_ERROR'))
})

test('screenshot-only results preserve missing tree and actual image encoding', async (t) => {
  const { client } = await start(t)
  const state = await client.getAppState({ appSessionId: 'control', includeAX: false, screenshot: { format: 'jpeg', jpegQuality: 0.6 } })
  assert.equal(state.tree.status, 'unavailable')
  assert.equal(state.screenshot.status, 'available')
  if (state.screenshot.status === 'available') {
    assert.equal(state.screenshot.image.mimeType, 'image/jpeg')
    assert.deepEqual([...state.screenshot.image.data], [255, 216, 255, 217])
  }
})

test('unsupported task resources fail startup and release the private process', async (t) => {
  const { connection, sessionId, child } = launch(t)
  await assert.rejects(connectClient(connection, sessionId, {}, { lockedUse: true }), hasCode('UNSUPPORTED_CAPABILITY'))
  assert.equal(child.exitCode, 0)
})

test('window enumeration distinguishes duplicate titles and rejects a foreign owner', async (t) => {
  const { client } = await start(t)
  const list = await client.getWindowInventory({ appSessionId: 'control' })
  assert.equal(list.complete, true)
  assert.deepEqual(list.windows, [{ id: 'window', title: 'Fixture' }, { id: 'other', title: 'Fixture' }])
  await assert.rejects(client.getWindowInventory({ appSessionId: 'other' }), hasCode('PROTOCOL_ERROR'))
})

for (const method of ['query', 'getAppState'] as const) {
  test(method + ' rejects a snapshot redirected to a different window of the same app', async (t) => {
    const { client } = await start(t)
    const target = { appSessionId: 'control', windowId: 'other' }
    await assert.rejects(method === 'query' ? client.query({ ...target, role: 'button' }) : client.getAppState(target),
      hasCode('PROTOCOL_ERROR'))
    await assert.rejects(client.listApps(), hasCode('CLOSED'))
  })
}

test('capability discovery works with a v2 runtime that only accepts empty parameters', async (t) => {
  const { client } = await start(t, 'legacy-capabilities')
  const result = await client.getCapabilities()
  assert.deepEqual(result.capabilities.map(item => item.name), ['click'])
})

test('a windows-only runtime retains its negotiated capabilities and uses the local selector', async (t) => {
  const { client } = await start(t, 'windows-only')
  const capabilities = await client.getCapabilities()
  assert.deepEqual(capabilities.capabilities.map(item => item.name), ['getWindowInventory'])
  const button = createLocator(client, { appSessionId: 'control', windowId: 'window' }, { name: '按钮' })
  assert.equal((await button.verify({ exists: true })).status, 'satisfied')
  await assert.rejects(button.find({ cursor: { snapshotId: 'old', token: 'token' } }), hasCode('UNSUPPORTED_CAPABILITY'))
})

for (const mode of ['page-foreign', 'page-count', 'page-snapshot']) {
  test(mode + ' cannot supply evidence of a unique target', async (t) => {
    const { client } = await start(t, mode)
    const button = createLocator(client, { appSessionId: 'control', windowId: 'window' }, { name: '按钮' })
    if (mode === 'page-snapshot') {
      await assert.rejects(button.find({ cursor: { snapshotId: 'changed', token: 'token' } }), hasCode('PROTOCOL_ERROR'))
    } else {
      await assert.rejects(button.act({ type: 'click' }), hasCode('PROTOCOL_ERROR'))
    }
    if (mode === 'page-count') assert.equal((await client.listApps())[0]?.name, 'clicks:0')
    else await assert.rejects(client.listApps(), hasCode('CLOSED'))
  })
}

test('delivery requests retain completed actions when capture fails and never repeat input', async t => {
  const { client } = await start(t, 'delivery')
  const state = await client.getAppState({ appSessionId: 'control' })
  const click = { type: 'click', appSessionId: 'control', snapshotId: state.id, elementId: 'button' } as const
  const receipt = await client.act(click, { includeDelivery: true })
  assert.equal(receipt.delivery, 'accessibility')
  assert.equal(receipt.observation.status, 'unavailable')
  const next = await client.getAppState({ appSessionId: 'control' })
  const result = await client.perform({ ...click, snapshotId: next.id }, { includeDelivery: true })
  assert.equal(result.delivery, 'appPost')
  assert.equal((await client.listApps())[0]?.name, 'clicks:2')
})

test('legacy runtimes execute once without fabricating delivery information', async t => {
  for (const mode of ['legacy-capabilities', 'controls-only']) {
    const { client } = await start(t, mode)
    const state = await client.getAppState({ appSessionId: 'control' })
    const receipt = await client.act({ type: 'click', appSessionId: 'control', snapshotId: state.id, elementId: 'button' }, { includeDelivery: true })
    assert.equal(receipt.delivery, undefined)
    assert.equal((await client.listApps())[0]?.name, 'clicks:1')
    if (mode === 'controls-only') assert.ok((await client.getCapabilities()).capabilities.some(c => c.name === 'queryControls'))
  }
})

test('malformed and foreign delivery receipts fail without a second action', async t => {
  for (const mode of ['delivery-invalid', 'delivery-foreign', 'delivery-denied']) {
    const { client } = await start(t, mode)
    const state = await client.getAppState({ appSessionId: 'control' })
    const request = client.act({ type: 'click', appSessionId: 'control', snapshotId: state.id, elementId: 'button' }, { includeDelivery: true })
    await assert.rejects(request, mode === 'delivery-denied' ? hasCode('UNSUPPORTED_CAPABILITY','none') : hasCode('PROTOCOL_ERROR','possible'))
    if (mode !== 'delivery-foreign') assert.equal((await client.listApps())[0]?.name, mode === 'delivery-denied' ? 'clicks:0' : 'clicks:1')
  }
})

test('starting a regular write before a fresh observation preserves dispatch order', async t => {
  for (const method of ['perform', 'act'] as const) {
    const { client } = await start(t)
    const input = { appSessionId: 'control' }
    const state = await client.getAppState(input)
    const write = client[method]({ type: 'click', ...input, snapshotId: state.id, elementId: 'button' })
    const [receipt] = await Promise.all([write, client.getAppState(input)])
    assert.equal(receipt.status, 'completed')
    assert.equal(receipt.delivery, undefined)
    assert.equal((await client.listApps())[0]?.name, 'clicks:1')
  }
})

test('compact AX negotiates down to the last compatible runtime and preserves unknown focus', async t => {
  const target = { appSessionId: 'control', windowId: 'window' }
  for (const mode of ['compact-ok', 'delivery-only', 'legacy-capabilities']) {
    const { client } = await start(t, mode)
    const view = await createAXObserver(client, target).read()
    assert.equal(view.kind, 'full')
    assert.equal(view.focusedElementId, mode === 'compact-ok' ? 'button' : null)
    assert.deepEqual(view.incomplete, [])
    if (mode === 'delivery-only') {
      assert.ok((await client.getCapabilities()).capabilities.some(c => c.name === 'actionDelivery'))
    }
  }
})

test('compact AX rejects unbounded requests, dangling focus and unexpected content without closing a valid session', async t => {
  const input = { appSessionId: 'control', windowId: 'window', includeScreenshot: false }
  for (const mode of ['compact-image', 'compact-text', 'compact-missing', 'compact-duplicate']) {
    const { client } = await start(t, mode)
    await assert.rejects(client.getAppState({ ...input, activation: 'allow' }, { compactAX: true }), hasCode('INVALID_ARGUMENT'))
    await assert.rejects(createAXObserver(client, { ...input, maxTreeNodes: 5001 }).read(), hasCode('INVALID_ARGUMENT'))
    await assert.rejects(createAXObserver(client, input).read(), hasCode('PROTOCOL_ERROR'))
    assert.equal((await client.getAppState(input)).tree.status, 'available')
  }
})

test('a compact AX observation redirected to another window closes the session', async t => {
  const { client } = await start(t, 'compact-foreign')
  await assert.rejects(createAXObserver(client, { appSessionId: 'control', windowId: 'window' }).read(), hasCode('PROTOCOL_ERROR'))
  await assert.rejects(client.listApps(), hasCode('CLOSED'))
})

const watched = { appSessionId: 'control', windowId: 'window' }
const clickFrom = (snapshotId: string): Action => ({
  type: 'click', appSessionId: watched.appSessionId, snapshotId, elementId: 'button'
})

test('coordination requires native window identity and a fresh observation by each member', async t => {
  const group = createDesktopCoordinator()
  const legacy = await start(t, 'legacy-capabilities')
  await assert.rejects(group.attach(legacy.client), hasCode('UNSUPPORTED_CAPABILITY'))
  const { client } = await start(t, 'compact-ok')
  const previous = await client.getAppState(watched)
  const member = await group.attach(client)
  await assert.rejects(group.attach(client), hasCode('INVALID_ARGUMENT'))
  await assert.rejects(createDesktopCoordinator().attach(member), hasCode('INVALID_ARGUMENT'))
  await assert.rejects(member.perform(clickFrom(previous.id)), hasCode('STALE_SNAPSHOT', 'none'))
  await assert.rejects(member.getWindowActivity(watched), hasCode('TARGET_UNAVAILABLE'))
  assert.throws(() => group.reportExternalInput(member, watched), hasCode('TARGET_UNAVAILABLE'))
  await member.getAppState(watched)
  assert.throws(() => createDesktopCoordinator().reportExternalInput(member, watched), hasCode('TARGET_UNAVAILABLE'))
  await member.stopAppSession({ appSessionId: 'control' })
  await assert.rejects(member.getWindowActivity(watched), hasCode('APP_SESSION_STOPPED'))
  assert.throws(() => group.reportExternalInput(member, watched), hasCode('TARGET_UNAVAILABLE'))
})

test('activity is window scoped, non-destructive and rechecks access before returning metadata', async t => {
  const group = createDesktopCoordinator()
  const first = await start(t, 'compact-ok')
  const second = await start(t, 'compact-ok')
  const a = await group.attach(first.client)
  const b = await group.attach(second.client)
  const other = { ...watched, windowId: 'other' }
  const page = await a.queryControls({ ...other, selector: { name: 'button' } })
  const original = await b.getAppState(watched)
  const before = await a.getAppState(watched)
  await b.perform(clickFrom(original.id))
  const notice = await a.getWindowActivity(watched)
  assert.ok(notice.status === 'observed' && notice.source === 'otherController')
  assert.ok(notice.fromMs <= notice.toMs)
  assert.deepEqual(Object.keys(notice).sort(), ['fromMs', 'source', 'status', 'toMs', 'windowId'])
  assert.deepEqual(await a.getWindowActivity(other), { status: 'unknown', windowId: page.windowId })
  assert.equal((await b.getWindowActivity(watched)).status, 'unknown')
  const list = first.client.getWindowInventory
  first.client.getWindowInventory = async () => { throw new ComputerUseError('PERMISSION_REQUIRED', 'revoked') }
  await assert.rejects(a.getWindowActivity(watched), hasCode('PERMISSION_REQUIRED'))
  first.client.getWindowInventory = async () => ({ appSessionId: 'control', windows: [], complete: false })
  await assert.rejects(a.getWindowActivity(watched), hasCode('TARGET_UNAVAILABLE'))
  first.client.getWindowInventory = list
  await assert.rejects(a.getWindowActivity(watched, { signal: AbortSignal.abort() }), hasCode('CANCELLED'))
  assert.deepEqual(await a.getWindowActivity(watched), notice)
  await assert.rejects(a.act(clickFrom(before.id)), hasCode('STALE_SNAPSHOT', 'none'))
  assert.equal((await a.listApps())[0]?.name, 'clicks:0')
  await a.getAppState(watched)
  assert.equal((await a.getWindowActivity(watched)).status, 'unknown')
})

test('external input invalidates a continuation and retained keyboard target without leaking contents', async t => {
  const group = createDesktopCoordinator()
  const { client } = await start(t, 'compact-ok')
  const a = await group.attach(client)
  const params = { ...watched, selector: { name: 'button' } }
  const page = await a.queryControls(params)
  group.reportExternalInput(a, watched)
  await assert.rejects(a.queryControls({ ...params, cursor: { snapshotId: page.snapshotId, token: 'next' } }),
    hasCode('STALE_SNAPSHOT', 'none'))
  const before = await a.getAppState(watched)
  await a.perform(clickFrom(before.id))
  group.reportExternalInput(a, watched)
  const notice = await a.getWindowActivity(watched)
  assert.ok(notice.status === 'observed' && notice.source === 'externalInput')
  await assert.rejects(a.perform({ type: 'typeText', appSessionId: 'control', snapshotId: before.id, text: 'private' }),
    hasCode('STALE_SNAPSHOT', 'none'))
  assert.equal((await a.listApps())[0]?.name, 'clicks:1')
})

test('input during a read retires that frame and even an identical AX revision after another read', async t => {
  const group = createDesktopCoordinator()
  const { client } = await start(t, 'compact-ok')
  const member = await group.attach(client)
  const observer = createAXObserver(member, watched)
  const initial = await observer.read()
  const reading = member.getAppState(watched)
  group.reportExternalInput(member, watched)
  await assert.rejects(reading, hasCode('STALE_SNAPSHOT', 'none'))
  await member.getAppState(watched)
  const field = createLocator(member, watched, { name: 'button' })
  await assert.rejects(field.act({ type: 'click' }, { ifRevision: { observer, revision: initial.revision } }),
    hasCode('STALE_SNAPSHOT', 'none'))
  const refreshed = await observer.read({ since: initial.revision })
  assert.equal(refreshed.kind, 'full')
  assert.notEqual(refreshed.revision, initial.revision)
  assert.equal((await member.listApps())[0]?.name, 'clicks:0')
})

test('overlapping writes and activation are refused immediately while a background read proceeds', async t => {
  const group = createDesktopCoordinator()
  const first = await start(t, 'compact-ok')
  const second = await start(t, 'compact-ok')
  const a = await group.attach(first.client)
  const b = await group.attach(second.client)
  const gate = Promise.withResolvers<void>()
  const perform = first.client.perform
  first.client.perform = async (...args) => { await gate.promise; return perform(...args) }
  const source = await a.getAppState(watched)
  const pending = a.perform(clickFrom(source.id))
  const read = await b.getAppState(watched)
  try {
    await assert.rejects(b.perform(clickFrom(read.id)), hasCode('TARGET_UNAVAILABLE', 'none'))
    await assert.rejects(b.getAppState({ ...watched, activation: 'allow' }), hasCode('TARGET_UNAVAILABLE', 'none'))
    await assert.rejects(b.resolveApp({ query: 'Counter', launch: true }), hasCode('TARGET_UNAVAILABLE', 'none'))
    assert.equal((await b.resolveApp({ query: 'Counter', launch: false })).id, 'app')
  } finally {
    gate.resolve()
    await pending
  }
  await assert.rejects(b.perform(clickFrom(read.id)), hasCode('STALE_SNAPSHOT', 'none'))
  assert.equal((await b.listApps())[0]?.name, 'clicks:0')
})

test('only possible or applied effects notify peers, and failed cleanup disables subsequent writes', async t => {
  const group = createDesktopCoordinator()
  const first = await start(t, 'compact-ok')
  const second = await start(t, 'compact-ok')
  const a = await group.attach(first.client)
  const b = await group.attach(second.client)
  for (const effect of ['none', 'applied', 'possible'] as const) {
    const frame = await a.getAppState(watched)
    await b.getAppState(watched)
    first.client.perform = async () => { throw new ComputerUseError('TARGET_UNAVAILABLE', 'injected', { effect }) }
    await assert.rejects(a.perform(clickFrom(frame.id)), hasCode('TARGET_UNAVAILABLE', effect))
    const notice = await b.getWindowActivity(watched)
    if (effect === 'none') assert.equal(notice.status, 'unknown')
    else assert.ok(notice.status === 'observed' && notice.source === (effect === 'applied' ? 'otherController' : 'unknown'))
  }
  const frame = await a.getAppState(watched)
  first.client.perform = async () => {
    throw new ComputerUseError('CLEANUP_FAILED', 'injected', { effect: 'possible', cleanup: 'unconfirmed' })
  }
  await assert.rejects(a.perform(clickFrom(frame.id)), hasCode('CLEANUP_FAILED'))
  const fresh = await b.getAppState(watched)
  await assert.rejects(b.act(clickFrom(fresh.id)), { code: 'CLOSED', cleanup: 'unconfirmed' })
})

test('only matching input interrupts an action, and confirmed completion wins the race', async t => {
  const group = createDesktopCoordinator()
  const { client } = await start(t, 'compact-ok')
  const member = await group.attach(client)
  const other = { ...watched, windowId: 'other' }
  await member.queryControls({ ...other, selector: { role: 'AXButton' } })
  const frame = await member.getAppState(watched)
  const gate = Promise.withResolvers<void>()
  let signal: AbortSignal | undefined
  client.perform = async (_, options) => {
    signal = options?.signal
    await gate.promise
    return { status: 'completed', appSessionId: 'control' }
  }
  const operation = member.perform(clickFrom(frame.id), { signal: new AbortController().signal })
  group.reportExternalInput(member, other)
  assert.equal(signal?.aborted, false)
  group.reportExternalInput(member, watched)
  assert.equal(signal?.aborted, true)
  gate.resolve()
  assert.equal((await operation).status, 'completed')
  await assert.rejects(member.perform(clickFrom(frame.id)), hasCode('STALE_SNAPSHOT', 'none'))
})

test('coordinated input preserves caller abort and cleanup blocks new input while allowing stop', async t => {
  const group = createDesktopCoordinator()
  const first = await start(t, 'compact-ok')
  const second = await start(t, 'compact-ok')
  const a = await group.attach(first.client)
  const b = await group.attach(second.client)
  const original = await a.getAppState(watched)
  const other = await b.getAppState(watched)
  first.client.perform = async (_, options) => {
    await once(options!.signal!, 'abort')
    throw new ComputerUseError('CANCELLED', 'Interrupted')
  }
  const abort = new AbortController()
  const pending = a.perform(clickFrom(original.id), { signal: abort.signal })
  abort.abort()
  await assert.rejects(pending, hasCode('CANCELLED', 'none'))
  const gate = Promise.withResolvers<void>()
  const stop = first.client.stopAppSession
  first.client.stopAppSession = async input => { await gate.promise; return stop(input) }
  const stopping = a.stopAppSession({ appSessionId: 'control' })
  await assert.rejects(b.perform(clickFrom(other.id)), hasCode('TARGET_UNAVAILABLE', 'none'))
  gate.resolve()
  await stopping
  assert.equal((await b.perform(clickFrom(other.id))).status, 'completed')
})

test('identical session and window strings cannot transfer activity to another process', async t => {
  const group = createDesktopCoordinator()
  const first = await start(t, 'compact-ok')
  const second = await start(t, 'compact-ok')
  const a = await group.attach(first.client)
  second.client.listAppSessions = async () => [
    { id: 'control', app: { id: 'different-process', name: 'Same title' }, status: 'active' }
  ]
  const b = await group.attach(second.client)
  const frame = await a.getAppState(watched)
  await assert.rejects(b.getAppState(watched), hasCode('PROTOCOL_ERROR'))
  await b.queryControls({ ...watched, selector: { role: 'AXButton' } })
  await a.perform(clickFrom(frame.id))
  assert.equal((await b.getWindowActivity(watched)).status, 'unknown')
  group.reportExternalInput(b, watched)
  assert.equal((await a.getWindowActivity(watched)).status, 'unknown')
})

test('a stopped session cannot return notices from an in-flight access check', async t => {
  const { client } = await start(t, 'compact-ok')
  const group = createDesktopCoordinator()
  const member = await group.attach(client)
  await member.getAppState(watched)
  group.reportExternalInput(member, watched)
  const gate = Promise.withResolvers<void>()
  client.getWindowInventory = async () => {
    await gate.promise
    return { appSessionId: 'control', complete: true, windows: [{ id: 'window', title: 'private' }] }
  }
  const pending = member.getWindowActivity(watched)
  await member.stopAppSession({ appSessionId: 'control' })
  gate.resolve()
  await assert.rejects(pending, hasCode('APP_SESSION_STOPPED'))
})

test('input gap requires affirmative support even if a runtime accepts unknown task options', async t => {
  const inputGap = { quietMs: 500, maxWaitMs: 0 }
  for (const mode of ['no-input-gap', 'normal']) {
    const { connection, sessionId, child } = launch(t, mode)
    await assert.rejects(connectClient(connection, sessionId, {}, { inputGap }), hasCode('UNSUPPORTED_CAPABILITY', 'none'))
    assert.equal(child.exitCode, 0)
  }
  const legacy = await start(t, 'no-input-gap')
  assert.equal((await legacy.client.getCapabilities()).capabilities.at(-1)?.name, 'compactAX')
  const matched = launch(t, 'compact-full')
  const client = await connectClient(matched.connection, matched.sessionId, {}, { inputGap })
  await client.close()
  const invalid = launch(t, 'compact-full')
  await assert.rejects(connectClient(invalid.connection, invalid.sessionId, {}, {
    inputGap: { ...inputGap, quietMs: 0 }
  }), hasCode('INVALID_ARGUMENT', 'none'))
})

test('native pointer notices apply only to the selected window and invalidate a retained action', async t => {
  const { client } = await start(t, 'compact-ok')
  const member = await createDesktopCoordinator().attach(client)
  const state = await member.getAppState(watched)
  const pointerActivity = { source: 'externalInput' as const, fromMs: 10, toMs: 20 }
  const list = client.getWindowInventory
  client.getWindowInventory = async input => {
    const result = await list(input)
    result.windows[0]!.pointerActivity = pointerActivity
    return result
  }
  const notice = { status: 'observed', windowId: 'window', ...pointerActivity }
  assert.deepEqual(await member.getWindowActivity(watched), notice)
  assert.deepEqual(await member.getWindowActivity(watched), notice)
  await assert.rejects(member.perform(clickFrom(state.id)), hasCode('STALE_SNAPSHOT', 'none'))
  assert.equal((await member.listApps())[0]?.name, 'clicks:0')
})

test('pointer monitoring requires explicit support while input gap stays usable on older runtimes', async t => {
  const old = launch(t, 'gap-only')
  await assert.rejects(connectClient(old.connection, old.sessionId, {}, { pointerActivity: true }),
    hasCode('UNSUPPORTED_CAPABILITY', 'none'))
  const compatible = launch(t, 'gap-only')
  const client = await connectClient(compatible.connection, compatible.sessionId, {}, {
    inputGap: { quietMs: 100, maxWaitMs: 0 }
  })
  assert.equal((await client.getCapabilities()).capabilities.at(-1)?.name, 'inputGap')
})

test('a late pointer notice cannot invalidate a newer observation', async t => {
  const { client } = await start(t, 'compact-ok')
  const member = await createDesktopCoordinator().attach(client)
  await member.getAppState(watched)
  const release = Promise.withResolvers<void>()
  const list = client.getWindowInventory
  client.getWindowInventory = async input => {
    const result = await list(input)
    result.windows[0]!.pointerActivity = { source: 'externalInput', fromMs: 10, toMs: 20 }
    await release.promise
    return result
  }
  const pending = member.getWindowActivity(watched)
  const fresh = await member.getAppState(watched)
  release.resolve()
  await assert.rejects(pending, hasCode('STALE_SNAPSHOT', 'none'))
  await member.perform(clickFrom(fresh.id))
  assert.equal((await member.listApps())[0]?.name, 'clicks:1')
})

for (const platform of ['linux', 'win32'] as const) {
  test(`${platform} coordinates session-local window IDs only through a shared identity`, async t => {
    const group = createDesktopCoordinator()
    async function member(windowId: string) {
      const { client } = await start(t, 'compact-ok')
      const { getCapabilities, getAppState, queryControls } = client
      const window = { id: windowId, title: 'Duplicate', coordinationId: 'native-1' }
      client.getCapabilities = async () => ({ ...await getCapabilities(), platform })
      client.getWindowInventory = async () => ({ appSessionId: 'control', windows: [window], complete: true })
      client.getAppState = async () => ({ ...await getAppState(watched), window })
      client.queryControls = async input => ({ ...await queryControls(input), coordinationId: window.coordinationId })
      return { client: await group.attach(client), target: { ...watched, windowId }, window }
    }
    const a = await member('session-a')
    const b = await member('session-b')
    const page = await a.client.queryControls({ ...a.target, selector: { action: 'click' } })
    const observed = await b.client.getAppState(b.target)
    await b.client.perform(clickFrom(observed.id))
    const notice = await a.client.getWindowActivity(a.target)
    assert.ok(notice.status === 'observed' && notice.source === 'otherController')
    await assert.rejects(a.client.act(clickFrom(page.snapshotId)), hasCode('STALE_SNAPSHOT', 'none'))
    await a.client.getAppState(a.target)
    group.reportExternalInput(a.client, a.target)
    assert.equal((await b.client.getWindowActivity(b.target)).status, 'observed')
    b.window.coordinationId = 'reused'
    await assert.rejects(b.client.getWindowActivity(b.target), hasCode('TARGET_UNAVAILABLE'))
  })
}
