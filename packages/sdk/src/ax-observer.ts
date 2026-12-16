import { randomUUID } from 'node:crypto'
import { isDeepStrictEqual } from 'node:util'
import { callBudget } from './connection.js'
import { activityGeneration } from './desktop-coordinator.js'
import { ComputerUseError } from './errors.js'
import type { ControlPage, Element, Rect } from './generated/protocol.js'
import type { CallOptions, Snapshot } from './types.js'
import { bindWindow, indexTree, type Observer, type WindowTarget } from './window-observation.js'

export interface AXView {
  appSessionId: string
  windowId: string
  snapshotId: string
  revision: string
  /** Null means focus could not be established in this observation. */
  focusedElementId: string | null
  elements: Element[]
  incomplete: ControlPage['incomplete']
}
export interface AXDelta extends Omit<AXView, 'elements' | 'incomplete'> {
  kind: 'delta'
  since: string
  removed: string[]
  added: { index: number; element: Element }[]
  updated: Element[]
  moved: { index: number; id: string; bounds?: Rect }[]
}
export type AXUpdate =
  | AXDelta
  | (AXView & { kind: 'full'; reason: 'initial' | 'baseline_missing' | 'incomplete' | 'delta_too_large' })
export interface AXObserver {
  read(options?: CallOptions & { since?: string }): Promise<AXUpdate>
}

/** A precondition tied to the latest complete frame from this observer. */
export interface AXRevision {
  observer: AXObserver
  revision: string
}

interface ObserverState {
  client: Observer
  request: WindowTarget
  baseline: AXView | undefined
  generation?: number | undefined
  pointerRevision?: string | undefined
  reading: boolean
}

// Keep the trusted comparison frame out of the caller's mutable view and release it with its observer.
const states = new WeakMap<AXObserver, ObserverState>()

export function checkRevision(expected: AXRevision, client: Observer, request: WindowTarget) {
  const state = states.get(expected?.observer)
  const base = state?.baseline
  const stale = () => new ComputerUseError('STALE_SNAPSHOT', 'The observed AX revision is no longer current')
  if (
    !state ||
    state.reading ||
    !base ||
    state.client !== client ||
    state.generation !== activityGeneration(client, request) ||
    base.revision !== expected.revision ||
    !isDeepStrictEqual(state.request, request)
  )
    throw stale()
  return ({ id, tree, pointerRevision }: Snapshot) => {
    if (
      state.reading ||
      state.baseline !== base ||
      state.pointerRevision !== pointerRevision ||
      state.generation !== activityGeneration(client, request) ||
      id === base.snapshotId ||
      tree.status !== 'available' ||
      tree.truncated.length ||
      (tree.focusedElementId ?? null) !== base.focusedElementId ||
      !isDeepStrictEqual(tree.elements, base.elements)
    )
      throw stale()
  }
}

function bytes(value: unknown) {
  return Buffer.byteLength(JSON.stringify(value))
}

// IDs identify slots in a serialized frame. Only the latest snapshot grants action references.
function diff(base: AXView, view: AXView): AXDelta {
  const { elements, incomplete: _, ...header } = view
  const delta: AXDelta = {
    ...header,
    kind: 'delta',
    since: base.revision,
    removed: [],
    added: [],
    updated: [],
    moved: []
  }
  const previous = new Map(base.elements.map((e) => [e.id, e]))
  const current = new Set(elements.map((e) => e.id))
  const retained: string[] = []
  for (const { id } of base.elements) (current.has(id) ? retained : delta.removed).push(id)
  let position = 0
  for (const [index, element] of elements.entries()) {
    const { id } = element
    const old = previous.get(id)
    if (!old) {
      delta.added.push({ index, element })
      continue
    }
    const reordered = retained[position++] !== id
    if (isDeepStrictEqual(old, element)) {
      if (reordered) delta.moved.push({ index, id })
      continue
    }
    if (element.bounds && isDeepStrictEqual({ ...old, bounds: element.bounds }, element)) {
      delta.moved.push({ index, id, bounds: element.bounds })
      continue
    }
    if (reordered || old.parentId !== element.parentId || !isDeepStrictEqual(old.bounds, element.bounds))
      delta.moved.push({ index, id })
    delta.updated.push(element)
  }
  return delta
}

function invalid(): never {
  throw new ComputerUseError('INVALID_ARGUMENT', 'Inconsistent AX delta')
}

/** Replay an SDK delta against its original, unmodified full view. Positions are final zero-based indices. */
export function applyAXDelta(base: AXView, delta: AXDelta): AXView {
  if (
    base.incomplete.length ||
    base.appSessionId !== delta.appSessionId ||
    base.windowId !== delta.windowId ||
    base.revision !== delta.since
  )
    throw new ComputerUseError('STALE_SNAPSHOT', 'AX delta requires its complete baseline')
  const { kind: _, since, removed, added, updated, moved, ...header } = delta
  const remaining = new Map(base.elements.map((e) => [e.id, e]))
  if (remaining.size !== base.elements.length) invalid()
  for (const id of removed) if (!remaining.delete(id)) invalid()
  for (const element of updated) {
    if (!remaining.has(element.id)) invalid()
    remaining.set(element.id, element)
  }
  const elements = new Array<Element>(remaining.size + added.length)
  function place(index: number, element: Element) {
    if (!Number.isInteger(index) || index < 0 || index >= elements.length || elements[index]) invalid()
    elements[index] = element
  }
  for (const { index, id, bounds } of moved) {
    const element = remaining.get(id)
    if (!element) invalid()
    place(index, bounds ? { ...element, bounds } : element)
    remaining.delete(id)
  }
  for (const { index, element } of added) place(index, element)
  let next = 0
  for (const element of remaining.values()) {
    while (elements[next]) next++
    elements[next++] = element
  }
  const ids = new Set(elements.map((e) => e.id))
  if (ids.size !== elements.length || (header.focusedElementId !== null && !ids.has(header.focusedElementId)))
    invalid()
  return { ...header, elements, incomplete: [] }
}

function boundedView(snapshot: Snapshot) {
  const { snapshotId, elements, incomplete } = indexTree(snapshot)
  let elementBytes = 2
  let length = 0
  for (const element of elements) {
    const size = bytes(element) + (length ? 1 : 0)
    if (elementBytes + size > 1024 * 1024 || length >= 5000) {
      const reason = length >= 5000 ? 'nodes' : 'bytes'
      if (!incomplete.includes(reason)) incomplete.push(reason)
      break
    }
    elementBytes += size
    length++
  }
  const visible = elements.slice(0, length)
  const focus = snapshot.tree.status === 'available' ? snapshot.tree.focusedElementId : undefined
  const focusedElementId =
    focus !== undefined && visible.some((e) => e.id === focus) && !incomplete.includes('hierarchy')
      ? focus
      : null
  const view: AXView = {
    appSessionId: snapshot.appSessionId,
    windowId: snapshot.window.id,
    snapshotId,
    focusedElementId,
    revision: randomUUID(),
    elements: visible,
    incomplete
  }
  return { view, elementBytes }
}

/** Retain one complete public AX frame for one immutable observation scope. */
export function createAXObserver(client: Observer, target: WindowTarget): AXObserver {
  const { observe, request } = bindWindow(client, target)
  const state: ObserverState = { client, request, baseline: undefined, reading: false }
  const observer: AXObserver = {
    async read(options = {}) {
      const { since } = options
      const { reading, baseline } = state
      if (reading || (since !== undefined && (typeof since !== 'string' || !since)))
        throw new ComputerUseError('INVALID_ARGUMENT', 'Expected sequential reads and a nonempty revision')
      const next = callBudget(options)
      state.reading = true
      try {
        const snapshot = await observe({ ...next(), compactAX: true })
        if (snapshot.id === baseline?.snapshotId)
          throw new ComputerUseError('STALE_SNAPSHOT', 'Expected a fresh AX observation')
        const generation = activityGeneration(client, request)
        const { view, elementBytes } = boundedView(snapshot)
        let result: AXUpdate
        if (view.incomplete.length) {
          result = { ...view, kind: 'full', reason: 'incomplete' }
        } else if (!baseline || since !== baseline.revision || state.generation !== generation ||
                   state.pointerRevision !== snapshot.pointerRevision) {
          result = { ...view, kind: 'full', reason: since === undefined ? 'initial' : 'baseline_missing' }
        } else {
          const delta = diff(baseline, view)
          if (
            !delta.added.length &&
            !delta.removed.length &&
            !delta.updated.length &&
            !delta.moved.length &&
            view.focusedElementId === baseline.focusedElementId
          )
            view.revision = delta.revision = baseline.revision
          const full = { ...view, kind: 'full', reason: 'delta_too_large' } as const
          // The array was already measured against the retention budget.
          const fullBytes = bytes({ ...full, elements: [] }) - 2 + elementBytes
          result = bytes(delta) < fullBytes ? delta : full
        }
        const retained = view.incomplete.length ? undefined : structuredClone(view)
        next()
        state.generation = generation
        state.pointerRevision = snapshot.pointerRevision
        state.baseline = retained
        return result
      } finally {
        state.reading = false
      }
    }
  }
  states.set(observer, state)
  return observer
}
