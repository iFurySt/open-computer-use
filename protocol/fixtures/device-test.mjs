import assert from 'node:assert/strict'
import { spawn, execFileSync } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { ComputerUse, createDesktopCoordinator, createLocator } from '../../packages/sdk/dist/index.js'
import { checkWindowAction } from './window-checks.mjs'

const windows = process.platform === 'win32'
assert.ok(windows || process.platform === 'linux', 'Run on an interactive Windows or Linux desktop')
const local = path => fileURLToPath(new URL(path, import.meta.url))
const runtimePath = process.env.COMPUTER_USE_RUNTIME_PATH ??
  local(`../../bin/${process.platform}-${process.arch}/open-computer-use${windows ? '.exe' : ''}`)
const name = windows ? 'CherrySDKActions' : 'cherry-linux-fixture'
const button = windows ? 'Update sibling' : 'Rename sibling'

function openFixture(directory) {
  if (!windows) {
    return spawn('python3', [local('../../apps/OpenComputerUseLinux/testdata/gtk_fixture.py'), '--list-windows'], {
      stdio: 'inherit', env: { ...process.env, NO_AT_BRIDGE: '0' }
    })
  }
  const exe = join(directory, name + '.exe')
  execFileSync('powershell.exe', ['-NoProfile', '-NonInteractive', '-File', local('windows-actions.ps1'), '-OutputPath', exe], { stdio: 'inherit' })
  return spawn(exe, [], { stdio: 'inherit' })
}

async function run(fixture) {
  const clients = []
  const group = createDesktopCoordinator()
  async function connect() {
    const client = await ComputerUse.start({ runtimePath })
    clients.push(client)
    return group.attach(client)
  }
  try {
    const a = await connect()
    const b = await connect()
    const { capabilities } = await a.getCapabilities()
    const status = key => capabilities.find(c => c.name === key)?.availability.status
    for (const key of ['getWindowInventory', 'compactAX', 'queryControls', 'actionDelivery']) {
      assert.equal(status(key), 'available', key)
    }
    console.log(process.platform, process.arch, 'inputGap', status('inputGap'))
    async function select(client) {
      for (let i = 0; i < 40; i++) {
        assert.equal(fixture.exitCode, null, 'Fixture exited early')
        const apps = (await client.listApps()).filter(app => app.name === name)
        assert.ok(apps.length <= 1, 'Close duplicate fixture instances')
        if (apps.length) {
          const { id: appSessionId } = await client.openAppSession({ appId: apps[0].id })
          const { windows: list, complete } = await client.getWindowInventory({ appSessionId })
          if (complete && list.length === 2) {
            assert.notEqual(list[0].coordinationId, list[1].coordinationId)
            const matches = []
            for (const { id: windowId } of list) {
              const target = { appSessionId, windowId }
              const page = await client.queryControls({ ...target, selector: { name: button } })
              assert.deepEqual(page.incomplete, [])
              if (page.matchCount === 1) matches.push({ target, page })
            }
            if (matches.length === 1) return matches[0]
          }
        }
        await delay(250)
      }
      assert.fail('Two accessible fixture windows and one update control were required')
    }
    if (status('inputGap') === 'available') {
      const guarded = await ComputerUse.start({ runtimePath, taskOptions: { inputGap: { quietMs: 2000, maxWaitMs: 0 } } })
      try {
        if (process.argv.includes('--input-gap')) {
          const { target } = await select(guarded)
          console.log('Move the mouse continuously for the next 4 seconds. No clicks needed.')
          await delay(3500)
          const request = { ...target, activation: 'allow', includeScreenshot: false }
          await assert.rejects(guarded.getAppState(request), { code: 'USER_ACTIVE', effect: 'none' })
          console.log('Stop moving the mouse and leave the keyboard idle for 4 seconds.')
          await delay(4000)
          assert.equal((await guarded.getAppState(request)).window.id, target.windowId)
          console.log('PASS active input rejected and quiet desktop accepted')
        }
      } finally {
        await guarded.close()
      }
    } else if (process.argv.includes('--input-gap')) {
      console.log('SKIP no reliable desktop input counter')
    }
    const first = await select(a)
    const peer = await select(b)
    assert.notEqual(first.target.windowId, peer.target.windowId)
    assert.equal(first.page.coordinationId, peer.page.coordinationId)
    const old = await b.queryControls({ ...peer.target, selector: { name: button } })
    console.log('PASS window selection and shared identity')
    await checkWindowAction(a, first.target, button)
    console.log('PASS compact delta, unique locator and accessibility delivery')
    await assert.rejects(b.perform({
      type: 'click', appSessionId: peer.target.appSessionId, snapshotId: old.snapshotId, elementId: old.matches[0].id
    }), { code: 'STALE_SNAPSHOT', effect: 'none' })
    const activity = await b.getWindowActivity(peer.target)
    assert.equal(activity.source, 'otherController')
    const { appSessionId, windowId } = first.target
    for (let i = 0; i < 20; i++) {
      const view = await a.getAppState({ appSessionId, windowId, includeScreenshot: false })
      const updated = windows ? view.tree.elements.some(e => e.name === 'Sibling updated') : view.window.title === 'Renamed sibling'
      if (updated) break
      if (i === 19) assert.fail('No application state change after click')
      await delay(150)
    }
    console.log('PASS peer invalidation and application readback')
    const close = createLocator(a, first.target, { name: 'Close sibling', action: 'click' })
    const result = await close.act({ type: 'click' })
    assert.equal(result.delivery, 'accessibility')
    for (let i = 0; i < 20; i++) {
      if ((await a.getWindowInventory({ appSessionId })).windows.length === 1) break
      await delay(150)
    }
    await assert.rejects(a.getAppState({ ...first.target, includeScreenshot: false }), { code: 'TARGET_UNAVAILABLE', effect: 'none' })
    console.log('PASS closed window cannot redirect to main window')
  } finally {
    const closed = await Promise.allSettled(clients.map(client => client.close()))
    for (const result of closed) if (result.status === 'rejected') throw result.reason
  }
}

const temp = await mkdtemp(join(tmpdir(), 'cherry-sdk-'))
try {
  const fixture = openFixture(temp)
  await once(fixture, 'spawn')
  try {
    await delay(1000)
    await run(fixture)
  } finally {
    if (fixture.exitCode === null && fixture.signalCode === null) {
      const ended = once(fixture, 'exit')
      fixture.kill()
      await ended
    }
  }
} finally {
  await rm(temp, { recursive: true, force: true, maxRetries: 3 })
}
console.log('PASS runtime and fixture cleanup')
