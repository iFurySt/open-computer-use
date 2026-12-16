import assert from 'node:assert/strict'
import { spawn, execFileSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { mkdtemp, readFile, rm, symlink } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { test } from 'node:test'
import { setTimeout as delay } from 'node:timers/promises'
import Ajv from 'ajv'
import { ComputerUse } from '../packages/sdk/dist/index.js'

const runtimePath = resolve(process.env.COMPUTER_USE_RUNTIME_PATH ?? (
  process.platform === 'darwin' ? 'dist/Cherry Computer Use (Dev).app'
    : process.platform === 'win32' ? 'dist/native/open-computer-use.exe' : 'dist/native/open-computer-use'
))
const executable = process.platform === 'darwin' ? join(runtimePath, 'Contents/MacOS/OpenComputerUse') : runtimePath
const schema = JSON.parse(await readFile(new URL('./schema.json', import.meta.url)))
const ajv = new Ajv({ strict: false })
ajv.addSchema(schema)
const validateResponse = ajv.compile({ $ref: `${schema.$id}#/definitions/RpcResponse` })

function connection(t) {
  const sessionId = randomUUID()
  const child = spawn(executable, ['serve', '--stdio', '--session-id', sessionId], { stdio: 'pipe', windowsHide: true })
  let stderr = ''
  child.stderr.on('data', data => { stderr += data })
  child.stdin.on('error', () => {})
  const exit = once(child, 'exit')
  const messages = []
  const waiters = []
  let buffer = Buffer.alloc(0)
  child.stdout.on('data', chunk => {
    buffer = Buffer.concat([buffer, chunk])
    while (true) {
      const end = buffer.indexOf('\r\n\r\n')
      if (end < 0) break
      const match = /^Content-Length: (\d+)$/im.exec(buffer.subarray(0, end).toString('ascii'))
      assert.ok(match, 'stdout must contain only framed protocol messages')
      const length = Number(match[1])
      if (buffer.length < end + 4 + length) break
      const message = JSON.parse(buffer.subarray(end + 4, end + 4 + length))
      buffer = buffer.subarray(end + 4 + length)
      assert.ok(validateResponse(message), JSON.stringify(validateResponse.errors))
      const waiter = waiters.shift()
      if (waiter) waiter(message)
      else messages.push(message)
    }
  })
  t.after(async () => {
    child.stdin.end()
    if (child.exitCode === null && child.signalCode === null) {
      const exited = await Promise.race([exit.then(() => true), delay(3000).then(() => false)])
      if (!exited) { child.kill('SIGKILL'); await exit }
    }
  })
  return {
    child, sessionId, exit, stderr: () => stderr,
    async receive() {
      if (messages.length) return messages.shift()
      let timer
      try {
        return await Promise.race([
          new Promise(resolve => waiters.push(resolve)),
          new Promise((_, reject) => { timer = setTimeout(() => reject(new Error(`Response timeout: ${stderr}`)), 10000) })
        ])
      } finally { clearTimeout(timer) }
    },
    send(id, method, params, fragment = false) {
      const body = Buffer.from(JSON.stringify({ jsonrpc: '2.0', ...(id === undefined ? {} : { id }), method, params }))
      const frame = Buffer.concat([Buffer.from(`Content-Length: ${body.length}\r\n\r\n`), body])
      if (fragment) {
        for (let offset = 0; offset < frame.length; offset += 7) child.stdin.write(frame.subarray(offset, offset + 7))
      } else child.stdin.write(frame)
    },
    async initialize() {
      this.send('初始化🙂', 'initialize', { sessionId, protocolVersion: 2 }, true)
      const response = await this.receive()
      assert.equal(response.id, '初始化🙂')
      assert.equal(response.result.sessionId, sessionId)
      assert.equal(response.result.ownership, 'private')
    }
  }
}

function agentPIDs(sessionId) {
  return execFileSync('ps', ['-axo', 'pid=,command='], { encoding: 'utf8' }).split('\n')
    .filter(line => line.includes('__computer-use-sdk-agent') && line.includes(sessionId))
    .map(line => Number(line.trim().split(/\s+/)[0]))
}

test('macOS shutdown acknowledgement is followed by a clean proxy exit across repeated sessions', { skip: process.platform !== 'darwin', timeout: 60000 }, async t => {
  for (let attempt = 0; attempt < 30; attempt++) {
    const runtime = connection(t)
    await runtime.initialize()
    runtime.send('close', 'shutdown', { sessionId: runtime.sessionId })
    assert.deepEqual((await runtime.receive()).result, { sessionId: runtime.sessionId, cleanup: 'complete' })
    assert.deepEqual(await runtime.exit, [0, null], `Session ${attempt}: ${runtime.stderr()}`)
  }
})

async function expectAgentExit(sessionId) {
  for (let attempt = 0; attempt < 40; attempt++) {
    if (agentPIDs(sessionId).length === 0) return
    await delay(100)
  }
  assert.deepEqual(agentPIDs(sessionId), [], 'owned app agent leaked')
}

test('public SDK starts two isolated native sessions and closes them independently', { timeout: 30000 }, async t => {
  const first = await ComputerUse.start({ runtimePath })
  t.after(() => first.close().catch(() => {}))
  const second = await ComputerUse.start({ runtimePath, taskOptions: { lockedUse: false } })
  t.after(() => second.close().catch(() => {}))
  const capabilities = await first.getCapabilities()
  assert.equal(capabilities.platform, process.platform)
  assert.deepEqual(await first.listAppSessions(), [])
  await assert.rejects(first.openAppSession({ appId: 'foreign' }), error => error.code === 'TARGET_UNAVAILABLE')
  await assert.rejects(first.stopAppSession({ appSessionId: 'foreign' }), error => error.code === 'APP_SESSION_NOT_FOUND')
  assert.deepEqual(await first.listAppSessions(), [])
  const capabilityNames = schema.definitions.Capability.properties.name.enum
  assert.deepEqual(capabilities.capabilities.map(item => item.name).sort(), [...capabilityNames].sort())
  await assert.rejects(first.listWindows({ appSessionId: 'foreign' }), { code: 'APP_SESSION_NOT_FOUND', effect: 'none' })
  // Linux global input (scroll, drag, pressKey) follows the session type; a declared type wins.
  await assert.rejects(first.getWindowInventory({ appSessionId: 'foreign' }), error =>
    error.code === 'APP_SESSION_NOT_FOUND' &&
    error.effect === 'none')
  await assert.rejects(first.queryControls({ appSessionId: 'foreign', windowId: '1', selector: { role: 'AXButton' } }),
    error => error.code === 'APP_SESSION_NOT_FOUND' && error.effect === 'none')
  const linux = process.platform === 'linux'
  const session = process.env.XDG_SESSION_TYPE
  const wayland = session ? session.toLowerCase() === 'wayland' : Boolean(process.env.WAYLAND_DISPLAY)
  // On Wayland, pointer input is unsupported and keys depend on the Wayland helper and portal.
  const x11Status = process.env.DISPLAY ? 'available' : 'unavailable'
  const expected = name => !wayland ? [x11Status] : name === 'drag' ? ['unsupported'] : ['available', 'unavailable', 'unsupported']
  const globalOnly = linux ? ['scroll', 'drag', 'pressKey'] : []
  const macOnly = ['query', 'selectText', 'screenshotFormats', 'lockedUse', 'backgroundKeyboard', 'pointerActivity']
  if (linux && wayland) macOnly.push('inputGap')
  assert.ok(capabilities.capabilities.every(item => process.platform !== 'darwin' && macOnly.includes(item.name)
    ? item.availability.status === 'unsupported'
    : globalOnly.includes(item.name)
    ? expected(item.name).includes(item.availability.status)
    : (linux && item.name === 'screenshot') || item.availability.status !== 'unsupported'), JSON.stringify(capabilities))
  await assert.rejects(first.act({ type: 'click', appSessionId: 'missing', snapshotId: 'not-a-snapshot', x: 0, y: 0 }), error =>
    error.code === 'APP_SESSION_NOT_FOUND' && error.effect === 'none')
  await first.close()
  const permissions = await second.getPermissionStatus()
  assert.ok(Array.isArray(permissions.permissions))
  await second.close()
})

test('macOS SDK resolves a local bundle symlink before starting the app agent', { skip: process.platform !== 'darwin', timeout: 20000 }, async t => {
  const directory = await mkdtemp(join(tmpdir(), 'computer-use-link-'))
  t.after(() => rm(directory, { recursive: true, force: true }))
  const linkedPath = join(directory, 'helper-link')
  await symlink(runtimePath, linkedPath)
  const client = await ComputerUse.start({ runtimePath: linkedPath })
  t.after(() => client.close().catch(() => {}))
  try {
    const status = await client.getPermissionStatus()
    assert.deepEqual(status.permissions.map(item => item.id).sort(), ['accessibility', 'screenRecording'])
  } finally { await client.close() }
})

test('native protocol checks ownership, parameters and framing before cleanup acknowledgement', { timeout: 20000 }, async t => {
  const runtime = connection(t)
  runtime.send('early', 'getCapabilities', {})
  assert.equal((await runtime.receive()).error.data.code, 'PROTOCOL_ERROR')
  runtime.send('wrong', 'initialize', { sessionId: 'someone-else', protocolVersion: 2 })
  assert.equal((await runtime.receive()).error.data.code, 'PROTOCOL_MISMATCH')
  runtime.send('old-version', 'initialize', { sessionId: runtime.sessionId, protocolVersion: 1 })
  assert.equal((await runtime.receive()).error.data.code, 'PROTOCOL_MISMATCH')
  await runtime.initialize()
  if (process.platform === 'darwin') assert.equal(agentPIDs(runtime.sessionId).length, 1)
  runtime.send('legacy', 'getCapabilities', {})
  const legacy = (await runtime.receive()).result
  assert.equal(legacy.capabilities.some(item => ['getWindowInventory', 'queryControls', 'actionDelivery', 'compactAX', 'inputGap', 'pointerActivity'].includes(item.name)), false)
  runtime.send('windows-only', 'getCapabilities', { extensions: ['getWindowInventory'] })
  const names = (await runtime.receive()).result.capabilities.map(item => item.name)
  assert.ok(names.includes('getWindowInventory') && !names.includes('queryControls'))
  runtime.send('params', 'getPermissionStatus', { unexpected: true })
  assert.equal((await runtime.receive()).error.data.code, 'INVALID_ARGUMENT')
  runtime.send('unsafe-ax', 'getAXState', { appSessionId: 'foreign', windowId: '1', activation: 'allow', includeScreenshot: false })
  assert.equal((await runtime.receive()).error.data.code, 'INVALID_ARGUMENT')
  runtime.send('retired-display', 'configureTask', { virtualDisplay: true })
  assert.equal((await runtime.receive()).error.data.code, 'INVALID_ARGUMENT')
  runtime.send('retired-placement', 'getAppState', { appSessionId: 'foreign', windowPlacement: 'agentDisplay' })
  assert.equal((await runtime.receive()).error.data.code, 'INVALID_ARGUMENT')
  runtime.send('unscoped', 'getAppState', { appId: 'foreign' })
  assert.equal((await runtime.receive()).error.data.code, 'INVALID_ARGUMENT')
  if (process.platform === 'darwin') {
    runtime.send('bad-permissions', 'requestPermissions', { ids: ['accessibility', 'unknown'] })
    const rejected = await runtime.receive()
    assert.equal(rejected.error.data.code, 'INVALID_ARGUMENT')
    assert.equal(rejected.error.data.effect, 'none')
  }
  runtime.send('wrong-close', 'shutdown', { sessionId: 'someone-else' })
  assert.equal((await runtime.receive()).error.data.code, 'INVALID_ARGUMENT')
  runtime.send('close', 'shutdown', { sessionId: runtime.sessionId })
  assert.deepEqual((await runtime.receive()).result, { sessionId: runtime.sessionId, cleanup: 'complete' })
  if (process.platform === 'darwin') assert.deepEqual(agentPIDs(runtime.sessionId), [], 'acknowledged before agent exit')
  assert.deepEqual(await runtime.exit, [0, null], runtime.stderr())
})

test('owner EOF closes native session and its macOS agent', { timeout: 20000 }, async t => {
  const runtime = connection(t)
  await runtime.initialize()
  runtime.child.stdin.end()
  assert.deepEqual(await runtime.exit, [0, null], runtime.stderr())
  if (process.platform === 'darwin') await expectAgentExit(runtime.sessionId)
})

test('malformed frames fail closed and release the native session', { timeout: 20000 }, async t => {
  for (const frame of ['Content-Length: 2\r\nContent-Length: 2\r\n\r\n{}', 'Content-Length: 2\r\n\r\n']) {
    const runtime = connection(t)
    await runtime.initialize()
    runtime.child.stdin.end(frame)
    const [code] = await runtime.exit
    assert.notEqual(code, 0, 'invalid or truncated frame must not be accepted as a clean EOF')
    if (process.platform === 'darwin') await expectAgentExit(runtime.sessionId)
  }
})

test('macOS app agent exits when its proxy is killed', { skip: process.platform !== 'darwin', timeout: 20000 }, async t => {
  const runtime = connection(t)
  await runtime.initialize()
  assert.equal(agentPIDs(runtime.sessionId).length, 1)
  runtime.child.kill('SIGKILL')
  await runtime.exit
  await expectAgentExit(runtime.sessionId)
})

test('task input gap requires a matching runtime and rejects invalid thresholds', { timeout: 20000 }, async t => {
  const runtime = connection(t)
  runtime.send('init', 'initialize', { protocolVersion: 2, sessionId: runtime.sessionId })
  assert.equal((await runtime.receive()).result.sessionId, runtime.sessionId)
  runtime.send('gap', 'getCapabilities', { extensions: ['inputGap'] })
  const discovery = await runtime.receive()
  const availability = discovery.result.capabilities.find(c => c.name === 'inputGap').availability
  const supported = availability.status === 'available'
  if (process.platform !== 'linux') assert.ok(supported)
  for (const inputGap of [null, {}, { quietMs: 0, maxWaitMs: 1 }, { quietMs: 50, maxWaitMs: true },
    { quietMs: 5001, maxWaitMs: 1 }, { quietMs: 1, maxWaitMs: 10001 }, { quietMs: 50, maxWaitMs: 0, extra: 1 }]) {
    runtime.send('invalid', 'configureTask', { inputGap })
    assert.equal((await runtime.receive()).error.data.code, 'INVALID_ARGUMENT')
  }
  runtime.send('configure', 'configureTask', { inputGap: { quietMs: 100, maxWaitMs: 0 } })
  const configured = await runtime.receive()
  if (supported) assert.equal(configured.result.status, 'configured')
  else assert.equal(configured.error.data.code, availability.reason.code)
  runtime.send('close', 'shutdown', { sessionId: runtime.sessionId })
  assert.equal((await runtime.receive()).result.cleanup, 'complete')
  assert.deepEqual(await runtime.exit, [0, null])
})

test('SDK startup preserves the original input gap during runtime resolution', { timeout: 20000 }, async t => {
  const taskOptions = { inputGap: { quietMs: 100, maxWaitMs: 0 } }
  const starting = ComputerUse.start({ runtimePath, taskOptions })
  taskOptions.inputGap.quietMs = 0
  if (process.platform === 'linux') {
    const outcome = await starting.catch(error => error)
    if (outcome instanceof Error) {
      assert.ok(['UNSUPPORTED_CAPABILITY', 'INPUT_ACTIVITY_UNKNOWN'].includes(outcome.code))
      assert.equal(outcome.effect, 'none')
      return
    }
  }
  const client = await starting
  t.after(() => client.close())
  assert.equal((await client.getCapabilities()).capabilities.find(c => c.name === 'inputGap').availability.status, 'available')
})

test('pointer activity is opt-in and requires native permission or explicit rejection', { timeout: 20000 }, async t => {
  const runtime = connection(t)
  runtime.send('init', 'initialize', { protocolVersion: 2, sessionId: runtime.sessionId })
  assert.equal((await runtime.receive()).result.sessionId, runtime.sessionId)
  runtime.send('pointer', 'getCapabilities', { extensions: ['pointerActivity'] })
  const { capabilities } = (await runtime.receive()).result
  const { availability } = capabilities.find(c => c.name === 'pointerActivity')
  for (const pointerActivity of [null, false, 1, 'true', {}]) {
    runtime.send('invalid', 'configureTask', { pointerActivity })
    assert.equal((await runtime.receive()).error.data.code, 'INVALID_ARGUMENT')
  }
  runtime.send('configure', 'configureTask', { pointerActivity: true })
  const configured = await runtime.receive()
  if (process.platform !== 'darwin') assert.equal(availability.status, 'unsupported')
  if (availability.status === 'available') assert.equal(configured.result.status, 'configured')
  else assert.deepEqual(configured.error.data, { code: availability.reason.code, effect: 'none' })
  runtime.send('close', 'shutdown', { sessionId: runtime.sessionId })
  assert.equal((await runtime.receive()).result.cleanup, 'complete')
  assert.deepEqual(await runtime.exit, [0, null])
})
