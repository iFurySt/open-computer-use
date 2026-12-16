import { ComputerUseError } from './errors.js'
import type { ControlPage, ControlQueryInput, Element } from './generated/protocol.js'
import type { CallOptions, ComputerUseClient, Snapshot } from './types.js'

export type WindowTarget = Omit<ControlQueryInput, 'selector' | 'limit' | 'cursor'>
export type Observer = Pick<ComputerUseClient, 'getAppState'>

export function bindWindow(client: Observer, target: WindowTarget) {
  const { appSessionId, windowId, maxTreeDepth, maxTreeNodes, textLimit } = target
  if (!appSessionId || !windowId)
    throw new ComputerUseError('INVALID_ARGUMENT', 'An explicit app session and window are required')
  const request = {
    appSessionId,
    windowId,
    ...(maxTreeDepth !== undefined && { maxTreeDepth }),
    ...(maxTreeNodes !== undefined && { maxTreeNodes }),
    ...(textLimit !== undefined && { textLimit })
  }
  const owned = (snapshot: Snapshot) =>
    snapshot.window.id === windowId && snapshot.appSessionId === appSessionId
  async function observe(options: CallOptions & { compactAX?: boolean }) {
    const snapshot = await client.getAppState(
      { ...request, activation: 'never', includeAX: true, includeScreenshot: false },
      options
    )
    if (options.signal?.aborted) throw new ComputerUseError('CANCELLED', 'Observation cancelled')
    if (!owned(snapshot)) throw new ComputerUseError('TARGET_UNAVAILABLE', 'Observation changed target')
    return snapshot
  }
  return { request, owned, observe }
}

// Validate a frame once, even when multiple checks need different tree traversal directions.
export function indexTree({ id: snapshotId, tree }: Snapshot) {
  const incomplete: ControlPage['incomplete'] = []
  const elements = tree.status === 'available' ? tree.elements : []
  const order: Element[] = []
  const index = { snapshotId, incomplete, elements, order }
  if (tree.status === 'unavailable') {
    const { code, message } = tree.reason
    if (code === 'PERMISSION_REQUIRED' || code === 'APP_SESSION_STOPPED' || code === 'CANCELLED') {
      throw new ComputerUseError(code, message)
    }
    incomplete.push('unavailable')
    return index
  }
  incomplete.push(...tree.truncated)
  const seen = new Set<string>()
  let ordered = true
  for (const element of elements) {
    if (seen.has(element.id)) {
      incomplete.push('hierarchy')
      return index
    }
    if (element.parentId !== undefined && !seen.has(element.parentId)) ordered = false
    seen.add(element.id)
  }
  // Native AX frames already place parents before children.
  if (ordered) return { ...index, order: elements }
  const children = new Map<string, Element[]>()
  for (const element of elements) {
    if (element.parentId === undefined) order.push(element)
    else {
      const siblings = children.get(element.parentId)
      if (siblings) siblings.push(element)
      else children.set(element.parentId, [element])
    }
  }
  for (const element of order) {
    for (const child of children.get(element.id) ?? []) order.push(child)
  }
  if (order.length !== elements.length) incomplete.push('hierarchy')
  return index
}
