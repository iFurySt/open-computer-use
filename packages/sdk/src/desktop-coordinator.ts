import { callBudget, checkOptions } from './connection.js'
import { ComputerUseError } from './errors.js'
import type { Action, AppSession, ControlQueryInput } from './generated/protocol.js'
import type {
  ActionOptions,
  ActionResult,
  CallOptions,
  ComputerUseClient,
  PerformResult,
  Snapshot
} from './types.js'

type Target = Pick<ControlQueryInput, 'appSessionId' | 'windowId'>
type Source = 'otherController' | 'externalInput' | 'unknown'
type Notice = { source: Source; fromMs: number; toMs: number }

export type WindowActivity =
  { status: 'unknown'; windowId: string } | ({ status: 'observed'; windowId: string } & Notice)

export interface CoordinatedClient extends ComputerUseClient {
  /** Non-destructive. A fresh observation supersedes the notice for that window. */
  getWindowActivity(target: Target, options?: CallOptions): Promise<WindowActivity>
}

export interface DesktopCoordinator {
  /** Use the returned client for all subsequent observations and actions. */
  attach(client: ComputerUseClient, options?: CallOptions): Promise<CoordinatedClient>
  /** Trusted host adapter only. Report independently attributed input on an already observed window. */
  reportExternalInput(client: CoordinatedClient, target: Target): void
}

interface Watch {
  coordinationId: string
  snapshotId: string
  generation: number
  notice?: Notice
  input?: AbortController
}
interface Control {
  appId: string
  windows: Map<string, Watch>
  pending: Set<{ windowId?: string; changed: boolean }>
  current?: { id: string; windowId: string }
}
type Owner = Map<string, Control>

const memberships = new WeakMap<object, Owner>()

// AX content can return to its original value after an intervening action.
export function activityGeneration(client: object, target: Target) {
  const watch = memberships.get(client)?.get(target.appSessionId)?.windows.get(target.windowId)
  if (watch?.notice) stale()
  return watch?.generation
}

function stale(): never {
  throw new ComputerUseError('STALE_SNAPSHOT', 'Window activity requires a fresh observation')
}

function controlFor(owner: Owner, appSessionId: string) {
  const control = owner.get(appSessionId)
  if (!control) throw new ComputerUseError('APP_SESSION_STOPPED', 'No active coordinated application session')
  return control
}

function remember(owner: Owner, session: AppSession) {
  if (session.status !== 'active') owner.delete(session.id)
  else if (!owner.has(session.id)) {
    owner.set(session.id, { appId: session.app.id, windows: new Map(), pending: new Set() })
  }
}

/** Coordinate cooperating private runtimes on one desktop in one host process. */
export function createDesktopCoordinator(): DesktopCoordinator {
  const owners = new Set<Owner>()
  let active = 0
  let unconfirmed = false
  let generation = 0

  function expire(control: Control, windowId: string, watch: Watch, { source, fromMs, toMs }: Notice) {
    if (control.current?.windowId === windowId) delete control.current
    const previous = watch.notice
    if (!previous) watch.generation = ++generation
    watch.notice = {
      source: previous && previous.source !== source ? 'unknown' : source,
      fromMs: Math.min(previous?.fromMs ?? fromMs, fromMs),
      toMs: Math.max(previous?.toMs ?? toMs, toMs)
    }
  }

  function record(appId: string, coordinationId: string, source: Source, fromMs: number, except?: Owner) {
    const toMs = Math.max(fromMs, Date.now())
    for (const owner of owners) {
      if (owner === except) continue
      for (const control of owner.values()) {
        if (control.appId !== appId) continue
        for (const read of control.pending) {
          const known = read.windowId && control.windows.get(read.windowId)
          if (!known || known.coordinationId === coordinationId) read.changed = true
        }
        for (const [windowId, watch] of control.windows) {
          if (watch.coordinationId !== coordinationId) continue
          expire(control, windowId, watch, { source, fromMs, toMs })
          watch.input?.abort()
        }
      }
    }
  }

  // Stop and close bypass contention. Keep new input out until every cleanup has settled.
  async function exclusive<T>(options: CallOptions, run: () => Promise<T>, cleanup = false) {
    checkOptions(options)
    if (!cleanup) {
      if (unconfirmed)
        throw new ComputerUseError('CLOSED', 'Desktop cleanup is unconfirmed', { cleanup: 'unconfirmed' })
      if (active) throw new ComputerUseError('TARGET_UNAVAILABLE', 'Another desktop operation is still running')
    }
    active++
    try {
      return await run()
    } catch (error) {
      if (error instanceof ComputerUseError && error.cleanup === 'unconfirmed') unconfirmed = true
      throw error
    } finally {
      active--
    }
  }

  function wrap(client: ComputerUseClient, owner: Owner, platform: string): CoordinatedClient {
    let closed = false
    function retire() {
      closed = true
      owners.delete(owner)
      owner.clear()
    }
    client.onClosed((event) => {
      if (event.cleanup === 'unconfirmed') unconfirmed = true
      retire()
    })

    function observed(control: Control, windowId: string, id: string, peer?: string) {
      const coordinationId = peer ?? (platform === 'darwin' ? windowId : undefined)
      if (!coordinationId) throw new ComputerUseError('UNSUPPORTED_CAPABILITY', 'Missing shared window identity')
      const watch: Watch = control.windows.get(windowId) ?? { generation: ++generation, snapshotId: id, coordinationId }
      if (watch.coordinationId !== coordinationId) stale()
      watch.snapshotId = id
      delete watch.notice
      control.windows.set(windowId, watch)
      control.current = { windowId, id }
    }

    async function read<T>(
      target: { appSessionId: string; windowId?: string },
      run: () => Promise<T>,
      frame: (result: T) => { id: string; windowId: string; appId?: string; coordinationId?: string | undefined },
      disruptive = false
    ) {
      const { appSessionId, windowId } = target
      const control = controlFor(owner, appSessionId)
      const pending = { ...(windowId && { windowId }), changed: false }
      control.pending.add(pending)
      try {
        const result = await run()
        if (owner.get(appSessionId) !== control)
          throw new ComputerUseError('APP_SESSION_STOPPED', 'Observation retired')
        const found = frame(result)
        if (found.appId !== undefined && found.appId !== control.appId)
          throw new ComputerUseError('PROTOCOL_ERROR', 'Observation changed application identity', {
            effect: disruptive ? 'possible' : 'none'
          })
        if (pending.changed || (windowId && windowId !== found.windowId)) {
          throw new ComputerUseError('STALE_SNAPSHOT', 'Window changed during observation', {
            effect: disruptive ? 'possible' : 'none'
          })
        }
        observed(control, found.windowId, found.id, found.coordinationId)
        return result
      } finally {
        control.pending.delete(pending)
      }
    }

    function snapshot(value: Snapshot) {
      return { id: value.id, windowId: value.window.id, appId: value.app.id, coordinationId: value.window.coordinationId }
    }

    function current(appSessionId: string, snapshotId: string) {
      const control = controlFor(owner, appSessionId)
      if (!control.current || control.current.id !== snapshotId) stale()
      return { control, windowId: control.current.windowId }
    }

    async function write<T extends PerformResult | ActionResult>(
      action: Action,
      options: ActionOptions,
      run: (options: ActionOptions) => Promise<T>
    ) {
      const { appSessionId, snapshotId } = action
      const { control, windowId } = current(appSessionId, snapshotId)
      const fromMs = Date.now()
      const watch = control.windows.get(windowId)!
      const interruption = new AbortController()
      const signal = options.signal ? AbortSignal.any([options.signal, interruption.signal]) : interruption.signal
      watch.input = interruption
      try {
        const result = await run({ ...options, signal })
        record(control.appId, watch.coordinationId, 'otherController', fromMs, owner)
        if ('observation' in result) {
          delete control.current
          if (result.observation.status === 'available' && !interruption.signal.aborted) {
            const next = result.observation.snapshot
            if (next.window.id === windowId && next.app.id === control.appId) observed(control, windowId, next.id, next.window.coordinationId)
          }
        }
        return result
      } catch (error) {
        const failure = error instanceof ComputerUseError ? error : undefined
        if (failure?.effect !== 'none') {
          delete control.current
          record(
            control.appId,
            watch.coordinationId,
            failure?.effect === 'applied' ? 'otherController' : 'unknown',
            fromMs,
            owner
          )
        }
        throw error
      } finally {
        delete watch.input
      }
    }

    const coordinated: CoordinatedClient = {
      ...client,
      async openAppSession(input, options) {
        const session = await client.openAppSession(input, options)
        if (!closed) remember(owner, session)
        return session
      },
      async stopAppSession(input, options = {}) {
        return exclusive(
          options,
          () => {
            owner.delete(input.appSessionId)
            return client.stopAppSession(input, options)
          },
          true
        )
      },
      async close() {
        retire()
        await exclusive({}, () => client.close(), true)
      },
      resolveApp(input, options = {}) {
        const run = () => client.resolveApp(input, options)
        return input.launch === false ? run() : exclusive(options, run)
      },
      requestPermissions(input, options = {}) {
        return exclusive(options, () => client.requestPermissions(input, options))
      },
      getAppState(input, options = {}) {
        const disruptive = input.activation === 'allow' || (input.windowPlacement ?? 'keep') !== 'keep'
        const run = () => read(input, () => client.getAppState(input, options), snapshot, disruptive)
        return disruptive ? exclusive(options, run) : run()
      },
      query(input, options) {
        return read(
          input,
          () => client.query(input, options),
          (result) => snapshot(result.snapshot)
        )
      },
      async queryControls(input, options) {
        if (!input.cursor) {
          return read(
            input,
            () => client.queryControls(input, options),
            (page) => ({ id: page.snapshotId, windowId: page.windowId, coordinationId: page.coordinationId })
          )
        }
        const {
          appSessionId,
          windowId,
          cursor: { snapshotId }
        } = input
        if (current(appSessionId, snapshotId).windowId !== windowId) stale()
        const page = await client.queryControls(input, options)
        current(appSessionId, snapshotId)
        return page
      },
      perform(action, options = {}) {
        return exclusive(options, () => write(action, options, (input) => client.perform(action, input)))
      },
      act(action, options = {}) {
        return exclusive(options, () => write(action, options, (input) => client.act(action, input)))
      },
      async getWindowActivity({ appSessionId, windowId }, options = {}) {
        const next = callBudget(options)
        const control = controlFor(owner, appSessionId)
        const watch = control.windows.get(windowId)
        if (!watch)
          throw new ComputerUseError('TARGET_UNAVAILABLE', 'Observe the window before requesting activity')
        const { snapshotId } = watch
        const list = await client.getWindowInventory({ appSessionId }, next())
        next()
        const window = list.windows.find(entry => entry.id === windowId)
        if (controlFor(owner, appSessionId) !== control || !window ||
          (window.coordinationId ?? (platform === 'darwin' ? windowId : undefined)) !== watch.coordinationId)
          throw new ComputerUseError('TARGET_UNAVAILABLE', 'Observed window is no longer available')
        const pointer = window.pointerActivity
        if (pointer) {
          if (pointer.fromMs > pointer.toMs) throw new ComputerUseError('PROTOCOL_ERROR', 'Invalid activity interval')
          if (watch.snapshotId !== snapshotId) stale()
          expire(control, windowId, watch, pointer)
        }
        return watch.notice ? { status: 'observed', windowId, ...watch.notice } : { status: 'unknown', windowId }
      }
    }
    memberships.set(coordinated, owner)
    return coordinated
  }

  return {
    async attach(client, options = {}) {
      const next = callBudget(options)
      if (memberships.has(client)) throw new ComputerUseError('INVALID_ARGUMENT', 'Client already coordinated')
      const owner: Owner = new Map()
      memberships.set(client, owner)
      try {
        const { platform, capabilities } = await client.getCapabilities(next())
        const windows = capabilities.find((c) => c.name === 'getWindowInventory')?.availability
        if (!windows || windows.status === 'unsupported')
          throw new ComputerUseError('UNSUPPORTED_CAPABILITY', 'Coordination requires window identities')
        if (windows.status === 'unavailable')
          throw new ComputerUseError(windows.reason.code, windows.reason.message)
        for (const session of await client.listAppSessions(next())) remember(owner, session)
        next()
        owners.add(owner)
        return wrap(client, owner, platform)
      } catch (error) {
        memberships.delete(client)
        throw error
      }
    },
    reportExternalInput(client, { appSessionId, windowId }) {
      const owner = memberships.get(client)
      const control = owner?.get(appSessionId)
      if (!owner || !owners.has(owner) || !control?.windows.has(windowId))
        throw new ComputerUseError('TARGET_UNAVAILABLE', 'No matching observed window in this coordinator')
      record(control.appId, control.windows.get(windowId)!.coordinationId, 'externalInput', Date.now())
    }
  }
}
