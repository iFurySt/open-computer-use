import { setTimeout as delay } from 'node:timers/promises'
import { checkRevision, type AXRevision } from './ax-observer.js'
import { callBudget } from './connection.js'
import { ComputerUseError } from './errors.js'
import { validateControlQueryInput, validateControlSelector } from './generated/validators.cjs'
import type {
  Action,
  ControlCursor,
  ControlMatch,
  ControlPage,
  ControlSelector,
  Element
} from './generated/protocol.js'
import type { ActionResult, CallOptions, ComputerUseClient } from './types.js'
import { bindWindow, indexTree, type Observer, type WindowTarget } from './window-observation.js'

export type { WindowTarget } from './window-observation.js'
export type ControlQueryResult = Omit<ControlPage, 'appSessionId' | 'windowId'>

type ElementAction<T> = T extends { elementId: string }
  ? Omit<T, 'appSessionId' | 'snapshotId' | 'elementId'>
  : never
export type LocatorAction = ElementAction<Action>
export interface TextEditExpectation {
  before: string
  /** Half-open UTF-16 selection in the original field. */
  start: number
  end: number
  text: string
}
export type ControlExpectation = { exists: boolean } | { value: string } | { edit: TextEditExpectation }
export interface WindowCondition {
  selector: ControlSelector
  expect: ControlExpectation
}
export interface CommitEvidence {
  selector: ControlSelector
  acceptedValue: string
  rejectedValue?: string
}
export interface Verification {
  snapshotId?: string
  status: 'satisfied' | 'unsatisfied' | 'unknown'
  reason:
    | 'matched'
    | 'mismatch'
    | 'partial_input'
    | 'ambiguous'
    | 'incomplete'
    | 'no_value'
    | 'unstable'
    | 'timeout'
  samples: number
}
export interface WaitOptions extends CallOptions {
  stableSamples?: number
  intervalMs?: number
  maxSamples?: number
}

export interface ActionAssessment {
  outcome: 'confirmed' | 'unverifiable'
  commit: 'committed' | 'not_committed' | 'unproven'
}

export interface ControlLocator {
  find(options?: CallOptions & { limit?: number; cursor?: ControlCursor }): Promise<ControlQueryResult>
  act(
    action: LocatorAction,
    options?: CallOptions & { commit?: CommitEvidence; ifRevision?: AXRevision }
  ): Promise<ActionResult & { assessment: ActionAssessment }>
  verify(expect: ControlExpectation, options?: CallOptions): Promise<Verification>
  waitFor(expect: ControlExpectation, options?: WaitOptions): Promise<Verification>
}

function invalid(message: string): never {
  throw new ComputerUseError('INVALID_ARGUMENT', message)
}

function positive(value: number, maximum: number): number {
  if (!Number.isInteger(value) || value < 1 || value > maximum) invalid('Invalid locator budget')
  return value
}

function matches(element: Element, match: ControlMatch): boolean {
  return (
    (match.name === undefined || match.name === element.name) &&
    (match.value === undefined || match.value === element.value) &&
    (match.role === undefined || match.role === element.role) &&
    (match.action === undefined || element.actions.includes(match.action))
  )
}

function select(
  index: ReturnType<typeof indexTree>,
  selector: ControlSelector,
  limit: number
): ControlQueryResult {
  const { elements, order, snapshotId, incomplete } = index
  const result: ControlQueryResult = {
    snapshotId,
    inspected: elements.length,
    matchCount: 0,
    matches: [],
    incomplete
  }
  if (incomplete.includes('hierarchy')) return result
  const ancestors = new Set<string>()
  const descendants = new Set<string>()
  if (selector.hasAncestor) {
    for (const element of order) {
      if (
        (element.parentId !== undefined && ancestors.has(element.parentId)) ||
        matches(element, selector.hasAncestor)
      )
        ancestors.add(element.id)
    }
  }
  if (selector.hasDescendant) {
    for (let i = order.length - 1; i >= 0; i--) {
      const element = order[i]!
      if (
        element.parentId !== undefined &&
        (descendants.has(element.id) || matches(element, selector.hasDescendant))
      )
        descendants.add(element.parentId)
    }
  }
  for (const element of elements) {
    if (
      !matches(element, selector) ||
      (selector.hasAncestor && (element.parentId === undefined || !ancestors.has(element.parentId))) ||
      (selector.hasDescendant && !descendants.has(element.id))
    )
      continue
    result.matchCount++
    if (result.matches.length < limit) result.matches.push(element)
  }
  return result
}

function evaluateEdit(actual: string | undefined, edit: TextEditExpectation): Verification {
  if (actual === undefined) return { status: 'unknown', reason: 'no_value', samples: 1 }
  const { before, start, end, text } = edit
  const left = before.slice(0, start)
  const right = before.slice(end)
  if (actual === left + text + right) return { status: 'satisfied', reason: 'matched', samples: 1 }
  if (actual !== before && actual.startsWith(left) && actual.endsWith(right)) {
    const inserted = actual.slice(left.length, actual.length - right.length)
    if (inserted && inserted.length < text.length && (text.startsWith(inserted) || text.endsWith(inserted))) {
      return { status: 'unsatisfied', reason: 'partial_input', samples: 1 }
    }
  }
  return { status: 'unsatisfied', reason: 'mismatch', samples: 1 }
}

function evaluate(query: ControlQueryResult, expect: ControlExpectation): Verification {
  if (query.incomplete.length) return { status: 'unknown', reason: 'incomplete', samples: 1 }
  if (query.matchCount > 1) return { status: 'unknown', reason: 'ambiguous', samples: 1 }
  const match = query.matches[0]
  if ('edit' in expect) return evaluateEdit(match?.value, expect.edit)
  if ('value' in expect && match && match.value === undefined) {
    return { status: 'unknown', reason: 'no_value', samples: 1 }
  }
  const met = 'value' in expect ? match?.value === expect.value : Boolean(match) === expect.exists
  return met
    ? { status: 'satisfied', reason: 'matched', samples: 1 }
    : { status: 'unsatisfied', reason: 'mismatch', samples: 1 }
}

function validateExpectation(expect: ControlExpectation) {
  if (!expect || typeof expect !== 'object' || Object.keys(expect).length !== 1)
    invalid('Expected one control condition')
  if ('edit' in expect) {
    if (!expect.edit || typeof expect.edit !== 'object') invalid('Invalid text edit')
    const { before, start, end, text } = expect.edit
    if (
      typeof before !== 'string' ||
      typeof text !== 'string' ||
      !text.isWellFormed() ||
      !Number.isInteger(start) ||
      !Number.isInteger(end) ||
      start < 0 ||
      end < start ||
      end > before.length ||
      !before.isWellFormed() ||
      !before.slice(0, start).isWellFormed() ||
      !before.slice(end).isWellFormed()
    ) {
      invalid('Expected text and a valid UTF-16 selection')
    }
  } else if (!('value' in expect ? typeof expect.value === 'string' : typeof expect.exists === 'boolean')) {
    invalid('Expected a value or existence condition')
  }
}

// Compare the evidence privately so different counterexamples cannot form a stable negative.
function sample(queries: ControlQueryResult[], expectations: ControlExpectation[]) {
  const checks = queries.map((query, i) => evaluate(query, expectations[i]!))
  const result =
    checks.find((check) => check.status === 'unknown') ??
    checks.find((check) => check.status === 'unsatisfied') ??
    checks[0]!
  const values = queries.map((query, i) =>
    'exists' in expectations[i]! ? query.matchCount > 0 : query.matches[0]?.value
  )
  return { result: { ...result, snapshotId: queries[0]!.snapshotId }, values }
}

type Sample = ReturnType<typeof sample>

async function poll(
  read: (options: CallOptions) => Promise<Sample>,
  options: WaitOptions
): Promise<Verification> {
  const next = callBudget(options)
  const max = positive(options.maxSamples ?? 30, 1000)
  const stable = positive(options.stableSamples ?? 2, max)
  const interval = positive(options.intervalMs ?? 100, 2_147_483_647)
  const signal = options.signal
  const seen = new Set<string>()
  let prior: Sample | undefined
  let consecutive = 0
  let samples = 0
  try {
    while (samples < max) {
      const current = await read(next())
      samples++
      const remaining = next()
      const { result, values } = current
      if (seen.has(result.snapshotId)) return { status: 'unknown', reason: 'unstable', samples }
      seen.add(result.snapshotId)
      const previous = prior
      const same =
        previous?.result.status === result.status && values.every((value, i) => value === previous.values[i])
      consecutive = same ? consecutive + 1 : 1
      prior = current
      if (consecutive >= stable && result.status === 'satisfied') return { ...result, samples }
      if (samples === max) {
        if (result.status === 'unknown' || consecutive >= stable) return { ...result, samples }
        return { status: 'unknown', reason: 'unstable', samples }
      }
      await delay(Math.min(interval, remaining.timeoutMs), undefined, { signal })
    }
  } catch (error) {
    if (signal?.aborted && error instanceof Error && error.name === 'AbortError') {
      throw new ComputerUseError('CANCELLED', 'Verification cancelled', { cause: error })
    }
    if (!(
      error instanceof ComputerUseError &&
      error.code === 'TIMEOUT' &&
      error.effect === 'none' &&
      !error.cleanup
    ))
      throw error
  }
  return { status: 'unknown', reason: 'timeout', samples }
}

function windowSampler(client: Observer, target: WindowTarget, conditions: readonly WindowCondition[]) {
  const { request, observe } = bindWindow(client, target)
  if (!Array.isArray(conditions) || !conditions.length || conditions.length > 16)
    invalid('Expected 1 to 16 window conditions')
  const checks: readonly WindowCondition[] = structuredClone(conditions)
  for (const check of checks) {
    if (!check || !validateControlQueryInput({ ...request, selector: check.selector }))
      invalid('Invalid window condition')
    validateExpectation(check.expect)
  }
  const expectations = checks.map((check) => check.expect)
  return async (options: CallOptions) => {
    const snapshot = indexTree(await observe(options))
    return sample(
      checks.map((check) => select(snapshot, check.selector, 1)),
      expectations
    )
  }
}

/** All checks must hold in the same complete observation of the selected window. */
export async function verifyWindow(
  client: Observer,
  target: WindowTarget,
  conditions: readonly WindowCondition[],
  options: CallOptions = {}
): Promise<Verification> {
  const next = callBudget(options)
  const read = windowSampler(client, target, conditions)
  return (await read(next())).result
}

/** Poll complete window observations without issuing any actions. */
export async function waitForWindow(
  client: Observer,
  target: WindowTarget,
  conditions: readonly WindowCondition[],
  options: WaitOptions = {}
): Promise<Verification> {
  return poll(windowSampler(client, target, conditions), options)
}

function unique(query: ControlQueryResult) {
  return !query.incomplete.length && query.matchCount === 1 ? query.matches[0] : undefined
}

function validateCommit(commit: CommitEvidence) {
  if (
    !commit ||
    !validateControlSelector(commit.selector) ||
    commit.selector.value !== undefined ||
    typeof commit.acceptedValue !== 'string' ||
    (commit.rejectedValue !== undefined &&
      (typeof commit.rejectedValue !== 'string' || commit.rejectedValue === commit.acceptedValue))
  ) {
    invalid('Expected a separate status selector and distinct commit values')
  }
}

/** Pin a selector to one window. Only cursor continuations reuse an observation. */
export function createLocator(
  client: Pick<ComputerUseClient, 'getAppState' | 'act'> & Partial<Pick<ComputerUseClient, 'queryControls'>>,
  target: WindowTarget,
  selector: ControlSelector
): ControlLocator {
  const { request, owned, observe } = bindWindow(client, target)
  const { appSessionId, windowId } = request
  const criteria = structuredClone(selector)
  if (!validateControlQueryInput({ ...request, selector: criteria }))
    invalid('Invalid control selector or target')
  async function read(options: CallOptions, limit = 1, cursor?: ControlCursor): Promise<ControlQueryResult> {
    const next = callBudget(options)
    if (client.queryControls) {
      try {
        const page = await client.queryControls(
          {
            ...request,
            selector: criteria,
            limit,
            ...(cursor !== undefined && { cursor })
          },
          next()
        )
        if (options.signal?.aborted) throw new ComputerUseError('CANCELLED', 'Locator cancelled')
        if (
          page.appSessionId !== appSessionId ||
          page.windowId !== windowId ||
          (cursor && cursor.snapshotId !== page.snapshotId)
        ) {
          throw new ComputerUseError('TARGET_UNAVAILABLE', 'Control query changed target')
        }
        const { snapshotId, inspected, matchCount, matches, incomplete, nextCursor } = page
        return { snapshotId, inspected, matchCount, matches, incomplete, ...(nextCursor && { nextCursor }) }
      } catch (error) {
        if (
          cursor !== undefined ||
          !(
            error instanceof ComputerUseError &&
            error.code === 'UNSUPPORTED_CAPABILITY' &&
            error.effect === 'none'
          )
        )
          throw error
      }
    }
    if (cursor !== undefined)
      throw new ComputerUseError('UNSUPPORTED_CAPABILITY', 'Native continuation unavailable')
    return select(indexTree(await observe(next())), criteria, limit)
  }
  return {
    async find(options = {}) {
      return read(options, positive(options.limit ?? 20, 100), options.cursor)
    },
    async act(action, options = {}) {
      const next = callBudget(options)
      const input = structuredClone(action)
      const commit = structuredClone(options.commit)
      if (commit !== undefined) validateCommit(commit)
      // The version, commit marker and target must all refer to the same pre-dispatch snapshot.
      const guard =
        options.ifRevision === undefined ? undefined : checkRevision(options.ifRevision, client, request)
      const snapshot = guard || commit ? await observe({ ...next(), compactAX: !!guard }) : undefined
      const before = snapshot && indexTree(snapshot)
      if (guard && snapshot) guard(snapshot)
      const query = before ? select(before, criteria, 1) : await read(next())
      const match = unique(query)
      if (!match) {
        throw new ComputerUseError('TARGET_UNAVAILABLE', 'Expected one control in a complete observation')
      }
      if (
        !['click', 'setValue', 'performSecondaryAction', 'selectText'].includes(input.type) ||
        !match.actions.includes(input.type) ||
        (input.type === 'performSecondaryAction' &&
          !match.secondaryActions.some((a) => a.id === input.actionId))
      ) {
        throw new ComputerUseError('UNSUPPORTED_CAPABILITY', 'Control does not offer the requested action')
      }
      const previous = before && commit ? unique(select(before, commit.selector, 1)) : undefined
      if (previous?.id === match.id) invalid('The edited control cannot prove application submission')
      const receipt = await client.act(
        { ...input, appSessionId, snapshotId: query.snapshotId, elementId: match.id },
        { ...next(), includeDelivery: true }
      )
      const { observation } = receipt
      if (observation.status === 'available' && !owned(observation.snapshot)) {
        return {
          status: receipt.status,
          ...(receipt.delivery && { delivery: receipt.delivery }),
          assessment: { outcome: 'unverifiable', commit: 'unproven' },
          observation: {
            status: 'unavailable',
            reason: { code: 'TARGET_UNAVAILABLE', message: 'Post-action window changed' }
          }
        }
      }
      const assessment: ActionAssessment = {
        outcome: 'unverifiable',
        commit: 'unproven'
      }
      if (
        observation.status === 'available' &&
        observation.snapshot.tree.status === 'available' &&
        observation.snapshot.id !== query.snapshotId
      ) {
        const index = indexTree(observation.snapshot)
        const current = unique(select(index, criteria, 1))
        if (input.type === 'setValue' && current && current.value === input.value)
          assessment.outcome = 'confirmed'
        if (commit && previous?.value !== undefined && current) {
          const marker = unique(select(index, commit.selector, 1))
          if (
            marker &&
            marker.id !== current.id &&
            marker.value !== undefined &&
            marker.value !== previous.value
          ) {
            if (marker.value === commit.acceptedValue) assessment.commit = 'committed'
            else if (marker.value === commit.rejectedValue) assessment.commit = 'not_committed'
          }
        }
      }
      return { ...receipt, assessment }
    },
    async verify(expect, options = {}) {
      validateExpectation(expect)
      const condition = structuredClone(expect)
      return sample([await read(options)], [condition]).result
    },
    async waitFor(expect, options = {}) {
      validateExpectation(expect)
      const condition = structuredClone(expect)
      return poll(async (budget) => sample([await read(budget)], [condition]), options)
    }
  }
}
