import { setImmediate } from 'node:timers/promises'
import { Socket } from 'node:net'
import { Transform } from 'node:stream'
import { createMessageConnection, ResponseError } from 'vscode-jsonrpc/node'

const sessionId = process.argv.includes('--session-id')
  ? process.argv[process.argv.indexOf('--session-id') + 1]
  : process.argv[2]
const mode = process.argv[3] ?? 'normal'
// Extra pipes are closable on Windows, unlike Node's process-wide standard handles.
const testPipes = process.argv.includes('--test-pipes')
const inputStream = testPipes ? new Socket({ fd: 4, readable: true, writable: false }) : process.stdin
const outputStream = testPipes ? new Socket({ fd: 5, readable: false, writable: true }) : process.stdout
const writer = new Transform({
  transform(chunk, _, callback) {
    void (async () => {
      for (let offset = 0; offset < chunk.length; offset += 17) {
        this.push(chunk.subarray(offset, offset + 17))
        await setImmediate()
      }
    })().then(() => callback(), callback)
  }
})
writer.pipe(outputStream)
const rpc = createMessageConnection(inputStream, writer)
let clicks = 0
let generation = 0
const id = () => `${sessionId}:${generation}`
const screenshot = {
  mimeType: 'image/png',
  width: 1,
  height: 1,
  dataBase64:
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAusB9Wl6ZAAAAABJRU5ErkJggg=='
}
function snapshot() {
  return {
    id: id(),
    appSessionId: mode === 'foreign-snapshot' ? 'foreign' : 'control',
    app: { id: 'app', name: '测试 🙂' },
    window: { id: 'window', title: 'Fixture' },
    inputChannel: { kind: 'accessibility' },
    tree: {
      status: 'available',
      truncated: [],
      elements: [
        {
          id: 'button',
          role: 'button',
          name: '按钮',
          value: String(clicks),
          actions: ['click'],
          secondaryActions: []
        }
      ]
    },
    screenshot: { status: 'available', image: screenshot }
  }
}
function error(code, effect = 'none') {
  return new ResponseError(-32000, code, { code, effect })
}
rpc.onRequest('initialize', (input) => {
  if (mode === 'bootstrap-exit') process.exit(8)
  if (mode === 'bootstrap-hang') return new Promise(() => {})
  return {
    protocolVersion: mode === 'mismatch' ? 99 : input.protocolVersion,
    sessionId: mode === 'wrong-owner' ? 'another-owner' : sessionId,
    runtimeVersion: 'fixture',
    ownership: 'private'
  }
})
rpc.onRequest('getCapabilities', (input) => {
  if (mode === 'legacy-capabilities' && Object.keys(input).length) return error('INVALID_ARGUMENT')
  if (mode === 'windows-only' && input.extensions?.includes('queryControls')) return error('INVALID_ARGUMENT')
  if (mode === 'controls-only' && input.extensions?.includes('actionDelivery')) return error('INVALID_ARGUMENT')
  if (mode === 'delivery-only' && input.extensions?.includes('compactAX')) return error('INVALID_ARGUMENT')
  if (mode === 'gap-only' && input.extensions?.includes('pointerActivity')) return error('INVALID_ARGUMENT')
  if (mode === 'no-input-gap' && input.extensions?.includes('inputGap')) return error('INVALID_ARGUMENT')
  if (mode === 'gap-only' || mode === 'no-input-gap' || mode.startsWith('compact-') || mode === 'windows-only' || mode === 'controls-only' || mode.startsWith('delivery') || mode.startsWith('page-')) {
    return {
      platform: 'darwin',
      capabilities: (input.extensions ?? []).map(name => ({ name, availability: { status: 'available' } }))
    }
  }
  return {
    platform: process.platform,
    capabilities: [{ name: 'click', availability: { status: 'available' } }]
  }
})
rpc.onRequest('getPermissionStatus', () => ({ permissions: [] }))
rpc.onRequest('requestPermissions', (input, token) => {
  const status = {
    permissions: input.ids.map((id) => ({
      id,
      label: id,
      status: 'unknown',
      interaction: 'systemSettings'
    }))
  }
  if (mode !== 'permission-wait') return status
  process.send?.('permission-opened')
  return new Promise((resolve) => {
    token.onCancellationRequested(() => process.send?.('permission-cancelled'))
    process.once('message', () =>
      resolve(token.isCancellationRequested ? error('CANCELLED', 'possible') : status)
    )
  })
})
rpc.onRequest('listApps', async () => {
  await setImmediate()
  return [{ id: 'app', name: `clicks:${clicks}` }]
})
let controlStatus
rpc.onRequest('openAppSession', (input) => {
  controlStatus = 'active'
  return { id: 'control', app: { id: input.appId, name: '测试 🙂' }, status: 'active' }
})
rpc.onRequest('listAppSessions', () => [{ id: 'control', app: { id: 'app', name: '测试 🙂' }, status: controlStatus }])
rpc.onRequest('listWindows', (input) => {
  if (input.appSessionId !== 'control') return error('APP_SESSION_NOT_FOUND')
  return [{ id: 'window', title: 'Fixture' }, { id: 'second', title: 'Second' }]
})
rpc.onRequest('stopAppSession', () => {
  controlStatus = 'stopped'
  if (mode === 'stop-failure') return error('CLEANUP_FAILED', 'possible')
  return { appSessionId: mode === 'wrong-app-stop' ? 'foreign' : 'control', status: 'stopped', cleanup: 'complete' }
})
rpc.onRequest('configureTask', (input) => {
  if (input.lockedUse || input.virtualDisplay) return error('UNSUPPORTED_CAPABILITY')
  return { status: 'configured' }
})
rpc.onRequest('query', (input) => {
  if (controlStatus !== 'active') return error('APP_SESSION_STOPPED')
  generation++
  const state = snapshot()
  state.screenshot = { status: 'unavailable', reason: { code: 'CAPTURE_NOT_REQUESTED', message: 'Screenshot was not requested' } }
  return { snapshot: state, truncated: false, stopReason: 'complete', visitedNodes: 2 }
})
rpc.onRequest('getAXState', (input) => {
  if (!mode.startsWith('compact-') || input.includeScreenshot !== false || input.activation !== 'never' ||
    input.windowId !== 'window' || input.appSessionId !== 'control') return error('INVALID_ARGUMENT')
  generation++
  const state = snapshot()
  if (mode !== 'compact-image') state.screenshot = { status: 'unavailable', reason: { code: 'CAPTURE_NOT_REQUESTED', message: 'Skipped capture' } }
  state.tree.focusedElementId = mode === 'compact-missing' ? 'other' : 'button'
  if (mode === 'compact-foreign') state.window.id = 'other'
  if (mode === 'compact-duplicate') state.tree.elements.push(state.tree.elements[0])
  if (mode === 'compact-text') state.tree.text = 'Unexpected outline'
  return state
})
rpc.onRequest('getAppState', (input) => {
  if (controlStatus !== 'active') return error('APP_SESSION_STOPPED')
  if (input.activation !== 'never') return error('INVALID_ARGUMENT')
  generation++
  if (mode === 'malformed') return { id: 'missing-fields' }
  if (mode === 'exit') process.exit(3)
  if (mode === 'eof') {
    outputStream.end()
    return new Promise(() => {})
  }
  if (mode === 'null-envelope' || mode === 'ambiguous-envelope') {
    const body = JSON.stringify(
      mode === 'null-envelope'
        ? null
        : {
            jsonrpc: '2.0',
            id: 'invalid',
            result: {},
            error: { code: 0, message: 'bad' }
          }
    )
    writer.write(
      Buffer.from(`Content-Length: ${Buffer.byteLength(body)}\r\n\r\n${body}`)
    )
    return new Promise(() => {})
  }
  if (mode === 'write-failure' || mode === 'backpressure') {
    process.once('message', () => {
      if (mode === 'write-failure') {
        inputStream.once('close', () => process.send?.('input-closed'))
        inputStream.destroy()
      } else {
        inputStream.pause()
        process.send?.('input-closed')
      }
      setInterval(() => {}, 1_000)
    })
  }
  const state = snapshot()
  if (input.windowId === 'second') state.window = { id: 'second', title: 'Second' }
  else if (input.windowId === 'closed') return error('TARGET_UNAVAILABLE')
  if (input.includeAX === false) state.tree = { status: 'unavailable', reason: { code: 'OBSERVATION_NOT_REQUESTED', message: 'Accessibility tree was not requested' } }
  if (input.screenshot?.format === 'jpeg') state.screenshot.image = { ...state.screenshot.image, mimeType: 'image/jpeg', dataBase64: Buffer.from([255, 216, 255, 217]).toString('base64') }
  if (input.includeScreenshot === false) state.screenshot = { status: 'unavailable', reason: { code: 'CAPTURE_NOT_REQUESTED', message: 'Screenshot was not requested' } }
  return state
})
rpc.onRequest('resolveApp', (input) => input.query === 'Counter' ? { id: 'app', name: 'Counter' } : error('TARGET_UNAVAILABLE'))
for (const method of ['actWithDelivery', 'performWithDelivery']) {
  rpc.onRequest(method, action => {
    if (mode === 'delivery-denied') return error('UNSUPPORTED_CAPABILITY')
    if (!mode.startsWith('delivery') || action.allowGlobalInput !== false) return error('INVALID_ARGUMENT')
    if (action.snapshotId !== id()) return error('STALE_SNAPSHOT')
    clicks++
    generation++
    const appSessionId = mode === 'delivery-foreign' ? 'foreign' : action.appSessionId
    if (method === 'performWithDelivery')
      return { appSessionId, delivery: 'appPost', result: { status: 'completed', appSessionId } }
    return {
      appSessionId, delivery: mode === 'delivery-invalid' ? 'unknown-route' : 'accessibility',
      result: { status: 'completed', observation: { status: 'unavailable', reason: { code: 'CAPTURE_FAILED', message: 'Lost capture' } } }
    }
  })
}
rpc.onRequest('perform', (action) => {
  if (controlStatus !== 'active') return error('APP_SESSION_STOPPED')
  if (action.snapshotId !== id()) return error('STALE_SNAPSHOT')
  if (action.allowGlobalInput !== false) return error('INVALID_ARGUMENT')
  clicks++
  generation++
  return { status: 'completed', appSessionId: mode === 'foreign-perform' ? 'other-control' : action.appSessionId }
})
rpc.onRequest('act', async (action, token) => {
  if (controlStatus !== 'active') return error('APP_SESSION_STOPPED')
  if (action.snapshotId !== id()) return error('STALE_SNAPSHOT')
  if (action.allowGlobalInput !== false) return error('INVALID_ARGUMENT')
  process.send?.('action-started')
  if (
    mode === 'cancel' ||
    mode === 'cancel-cleanup-failure' ||
    mode === 'ignore-cancel' ||
    mode === 'late-completion'
  ) {
    return new Promise((resolve) =>
      token.onCancellationRequested(() => {
        process.send?.('cancel-received')
        if (mode === 'ignore-cancel') return
        if (mode === 'cancel-cleanup-failure') return resolve(error('CLEANUP_FAILED', 'possible'))
        if (mode === 'late-completion') {
          clicks++
          generation++
          resolve({
            status: 'completed',
            observation: { status: 'available', snapshot: snapshot() }
          })
        } else {
          process.once('message', () => resolve(error('CANCELLED')))
        }
      })
    )
  }
  clicks++
  generation++
  if (mode === 'error-after-effect') return error('CAPTURE_FAILED', 'applied')
  if (mode === 'capture-failure')
    return {
      status: 'completed',
      observation: {
        status: 'unavailable',
        reason: { code: 'CAPTURE_FAILED', message: 'Screenshot failed' }
      }
    }
  return {
    status: 'completed',
    observation: { status: 'available', snapshot: snapshot() }
  }
})
rpc.onRequest('shutdown', () => {
  if (mode === 'shutdown-hang') return new Promise(() => {})
  setTimeout(() => {
    rpc.dispose()
    writer.end(() => {
      if (mode === 'shutdown-signal') process.kill(process.pid, 'SIGTERM')
      else process.exit(mode === 'shutdown-nonzero' ? 3 : 0)
    })
  }, 50)
  return {
    sessionId: mode === 'wrong-shutdown-owner' ? 'another-owner' : sessionId,
    cleanup: 'complete'
  }
})
inputStream.on('end', () => process.exit(0))
rpc.listen()

rpc.onRequest('getAppIcon', (input) => input.identity === 'missing'
  ? { status: 'unavailable' }
  : { status: 'available', icon: { mimeType: 'image/png', dataBase64: input.identity === 'oversized' ? 'YQ=='.repeat(20000) : 'aWNvbg==' } })

rpc.onRequest('getWindowInventory', () => ({
  appSessionId: 'control', complete: true,
  windows: [{ id: 'window', title: 'Fixture' }, { id: 'other', title: 'Fixture' }]
}))

rpc.onRequest('queryControls', (input) => {
  if (mode === 'windows-only') return error('PERMISSION_REQUIRED')
  return {
    appSessionId: 'control', windowId: mode === 'page-foreign' ? 'foreign' : input.windowId,
    snapshotId: 'original', inspected: 2, matchCount: mode === 'page-count' ? 2 : 1,
    matches: snapshot().tree.elements, incomplete: []
  }
})
