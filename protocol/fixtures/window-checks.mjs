import assert from 'node:assert/strict'
import { createAXObserver, createLocator } from '../../packages/sdk/dist/index.js'

// The fixture exposes exactly one update button in its secondary window.
export async function checkWindowAction(client, target, name) {
  const observer = createAXObserver(client, target)
  const first = await observer.read()
  assert.equal(first.kind, 'full')
  assert.deepEqual(first.incomplete, [])
  const second = await observer.read({ since: first.revision })
  assert.notEqual(second.snapshotId, first.snapshotId)
  assert.equal(second.kind, 'delta')
  assert.equal(second.revision, first.revision)
  const selector = { name, action: 'click' }
  const page = await client.queryControls({ ...target, selector })
  assert.ok(page.coordinationId)
  assert.deepEqual(page.incomplete, [])
  assert.equal(page.matchCount, 1)
  const result = await createLocator(client, target, selector).act({ type: 'click' })
  assert.equal(result.delivery, 'accessibility')
  assert.equal(result.observation.status, 'available')
  assert.equal(result.observation.snapshot.window.id, target.windowId)
  assert.equal(result.observation.snapshot.window.coordinationId, page.coordinationId)
  return result
}
