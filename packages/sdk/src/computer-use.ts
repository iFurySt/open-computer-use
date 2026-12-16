import { randomUUID } from 'node:crypto'
import { callBudget, checkOptions, RuntimeConnection } from './connection.js'
import { ComputerUseError } from './errors.js'
import type * as Wire from './generated/protocol.js'
import * as validators from './generated/validators.cjs'
import { launchRuntime, resolveRuntimePath } from './runtime.js'
import type {
  ActionOptions,
  CallOptions,
  ComputerUseClient,
  Snapshot,
  StartOptions
} from './types.js'

function input<T>(
  value: unknown,
  validate: (value: unknown) => value is T
): asserts value is T {
  if (!validate(value))
    throw new ComputerUseError(
      'INVALID_ARGUMENT',
      'Invalid Computer Use request parameters'
    )
}

function snapshotOwner({ appSessionId, windowId }: Wire.ObserveInput) {
  return (snapshot: Wire.Snapshot) => snapshot.appSessionId === appSessionId &&
    (windowId === undefined || snapshot.window.id === windowId)
}

function validateCompactAX(value: unknown): value is Wire.Snapshot {
  if (!validators.validateSnapshot(value) || value.screenshot.status !== 'unavailable') return false
  const { tree } = value
  if (tree.status === 'unavailable') return true
  const { text, focusedElementId, elements } = tree
  return text === undefined && (focusedElementId === undefined ||
    elements.filter(element => element.id === focusedElementId).length === 1)
}

function decodeSnapshot(snapshot: Wire.Snapshot): Snapshot {
  if (snapshot.screenshot.status === 'unavailable')
    return { ...snapshot, screenshot: snapshot.screenshot }
  const { dataBase64, ...image } = snapshot.screenshot.image
  return {
    ...snapshot,
    screenshot: {
      status: 'available',
      image: {
        ...image,
        data: new Uint8Array(Buffer.from(dataBase64, 'base64'))
      }
    }
  }
}

export async function connectClient(
  connection: RuntimeConnection,
  sessionId: string,
  options: CallOptions = {},
  taskOptions?: Wire.TaskOptions
): Promise<ComputerUseClient> {
  let compactAX: boolean | undefined
  let controlQueries: boolean | undefined
  let deliverySupported: boolean | undefined
  try {
    if (taskOptions !== undefined) input(taskOptions, validators.validateTaskOptions)
    const task = structuredClone(taskOptions)
    const result = await connection.request(
      'initialize',
      { protocolVersion: 2, sessionId },
      validators.validateInitializeResult,
      options
    )
    if (
      result.protocolVersion !== 2 ||
      result.sessionId !== sessionId ||
      result.ownership !== 'private'
    ) {
      throw new ComputerUseError(
        'PROTOCOL_MISMATCH',
        'Runtime does not support this private SDK session'
      )
    }
    if (task !== undefined) {
      const next = callBudget(options)
      const required = (['inputGap', 'pointerActivity'] as const).filter(name => task[name] !== undefined)
      if (required.length) {
        const { capabilities } = await getCapabilities(next())
        for (const name of required) {
          const support = capabilities.find(entry => entry.name === name)?.availability
          if (!support || support.status === 'unsupported')
            throw new ComputerUseError('UNSUPPORTED_CAPABILITY', `Runtime does not support ${name}`)
          if (support.status === 'unavailable') throw new ComputerUseError(support.reason.code, support.reason.message)
        }
      }
      await connection.request('configureTask', task, validators.validateTaskOptionsResult, next())
    }
  } catch (cause) {
    try {
      await connection.close()
    } catch {}
    throw cause
  }
  async function getCapabilities(options: CallOptions = {}) {
    // Older v2 runtimes reject unknown extensions. Discovery is read-only and shares one deadline.
    const next = callBudget(options)
    const requests: Wire.CapabilityRequest[] = [
      { extensions: ['getWindowInventory', 'queryControls', 'actionDelivery', 'compactAX', 'inputGap', 'pointerActivity'] },
      { extensions: ['getWindowInventory', 'queryControls', 'actionDelivery', 'compactAX', 'inputGap'] },
      { extensions: ['getWindowInventory', 'queryControls', 'actionDelivery', 'compactAX'] },
      { extensions: ['getWindowInventory', 'queryControls', 'actionDelivery'] },
      { extensions: ['getWindowInventory', 'queryControls'] }, { extensions: ['getWindowInventory'] }, {}
    ]
    for (const request of requests) {
      try {
        const result = await connection.request('getCapabilities', request, validators.validateCapabilities, next())
        compactAX = result.capabilities.some(entry =>
          entry.name === 'compactAX' && entry.availability.status !== 'unsupported')
        deliverySupported = result.capabilities.some(entry =>
          entry.name === 'actionDelivery' && entry.availability.status !== 'unsupported')
        controlQueries = result.capabilities.some(entry =>
          entry.name === 'queryControls' && entry.availability.status !== 'unsupported')
        return result
      } catch (error) {
        if (!request.extensions || !(error instanceof ComputerUseError &&
            error.code === 'INVALID_ARGUMENT' && error.effect === 'none')) throw error
      }
    }
    throw new ComputerUseError('PROTOCOL_ERROR', 'Capability discovery failed')
  }
  function prepareAction(params: Wire.Action, options: ActionOptions) {
    input(params, validators.validateAction)
    const action = { allowGlobalInput: false, ...structuredClone(params) }
    const next = callBudget(options)
    const requested = options.includeDelivery === true
    // Only yield for discovery. Otherwise a later observation could invalidate this snapshot first.
    const discovery = requested && deliverySupported === undefined ? getCapabilities(next()) : undefined
    return { action, next, requested, discovery }
  }
  return {
    getCapabilities,
    getPermissionStatus: (options) =>
      connection.request(
        'getPermissionStatus',
        {},
        validators.validatePermissionStatus,
        options
      ),
    requestPermissions: async (params, options) => {
      input(params, validators.validatePermissionRequest)
      return connection.request(
        'requestPermissions',
        params,
        validators.validatePermissionStatus,
        { ...options, timeoutMs: options?.timeoutMs ?? 300_000 },
        'possible'
      )
    },
    getAppIcon: async (params, options) => {
      input(params, validators.validateAppIconInput)
      return connection.request('getAppIcon', params, validators.validateAppIconResult, options)
    },
    listApps: (options) =>
      connection.request('listApps', {}, validators.validateAppList, options),
    resolveAppIdentity: async (params, options) => {
      input(params, validators.validateAppIdentityInput)
      return connection.request('resolveAppIdentity', params, validators.validateAppIdentity, options)
    },
    resolveApp: async (params, options) => {
      input(params, validators.validateResolveAppInput)
      return connection.request('resolveApp', params, validators.validateAppInfo, options, params.launch === false ? 'none' : 'possible')
    },
    openAppSession: async (params, options) => {
      input(params, validators.validateOpenAppSessionInput)
      return connection.request(
        'openAppSession',
        params,
        validators.validateAppSession,
        options,
        'none',
        (value) => value.app.id === params.appId && value.status === 'active'
      )
    },
    listAppSessions: (options) =>
      connection.request(
        'listAppSessions',
        {},
        validators.validateAppSessionList,
        options
      ),
    stopAppSession: async (params, options) => {
      input(params, validators.validateAppSessionInput)
      return connection.request(
        'stopAppSession',
        params,
        validators.validateStopAppSessionResult,
        options,
        'none',
        (value) => value.appSessionId === params.appSessionId
      )
    },
    listWindows: async (params, options) => {
      input(params, validators.validateAppSessionInput)
      return connection.request('listWindows', params, validators.validateWindowList, options)
    },
    getWindowInventory: async (params, options) => {
      input(params, validators.validateAppSessionInput)
      const { appSessionId } = params
      return connection.request('getWindowInventory', params, validators.validateWindowInventory, options,
        taskOptions?.lockedUse ? 'possible' : 'none',
        (value) => value.appSessionId === appSessionId &&
          new Set(value.windows.map(window => window.id)).size === value.windows.length)
    },
    queryControls: async (params, options = {}) => {
      input(params, validators.validateControlQueryInput)
      const request = structuredClone(params)
      const next = callBudget(options)
      if (controlQueries === undefined) await getCapabilities(next())
      if (!controlQueries) throw new ComputerUseError('UNSUPPORTED_CAPABILITY', 'Native control queries unavailable')
      const { appSessionId, windowId, cursor, limit = 20 } = request
      const page = await connection.request('queryControls', request, validators.validateControlPage,
        next(), taskOptions?.lockedUse ? 'possible' : 'none',
        (value) => value.appSessionId === appSessionId && value.windowId === windowId &&
          (!cursor || value.snapshotId === cursor.snapshotId) &&
          (!value.nextCursor || value.nextCursor.snapshotId === value.snapshotId))
      if (page.matchCount > page.inspected || page.matches.length > Math.min(limit, page.matchCount) ||
          new Set(page.matches.map(match => match.id)).size !== page.matches.length ||
          (page.nextCursor && (!page.matches.length || page.matches.length === page.matchCount ||
            page.nextCursor.token === cursor?.token)) ||
          (!cursor && !page.nextCursor && !page.incomplete.length && page.matchCount !== page.matches.length)) {
        throw new ComputerUseError('PROTOCOL_ERROR', 'Inconsistent control query coverage')
      }
      return page
    },
    query: async (params, options) => {
      input(params, validators.validateQueryInput)
      const owned = snapshotOwner(params)
      const result = await connection.request('query', params, validators.validateQueryResult, options, 'possible',
        (value) => owned(value.snapshot))
      return { ...result, snapshot: decodeSnapshot(result.snapshot) }
    },
    getAppState: async (params, options = {}) => {
      input(params, validators.validateObserveInput)
      const request: Wire.ObserveInput = { activation: 'never', ...params }
      const next = callBudget(options)
      const requested = options.compactAX === true
      if (requested) {
        if (!request.windowId || request.activation !== 'never' || request.includeScreenshot !== false ||
            request.includeAX === false || request.screenshot || (request.windowPlacement ?? 'keep') !== 'keep' ||
            (request.maxTreeNodes ?? 1) > 5000 || (request.maxTreeDepth ?? 1) > 256) {
          throw new ComputerUseError('INVALID_ARGUMENT', 'Expected a bounded read-only AX window observation')
        }
        if (compactAX === undefined) await getCapabilities(next())
      }
      const compact = requested && compactAX
      const owned = snapshotOwner(request)
      return decodeSnapshot(
        await connection.request(
          compact ? 'getAXState' : 'getAppState',
          request,
          compact ? validateCompactAX : validators.validateSnapshot,
          next(),
          taskOptions?.lockedUse || request.activation === 'allow' || (request.windowPlacement && request.windowPlacement !== 'keep') ? 'possible' : 'none',
          owned
        )
      )
    },
    perform: async (params, options = {}) => {
      const { action, next, requested, discovery } = prepareAction(params, options)
      if (discovery) await discovery
      if (requested && deliverySupported) {
        const receipt = await connection.request(
          'performWithDelivery', action, validators.validatePerformDeliveryResult, next(), 'possible',
          value => value.appSessionId === action.appSessionId && value.result.appSessionId === action.appSessionId
        )
        return { ...receipt.result, delivery: receipt.delivery }
      }
      return connection.request('perform', action, validators.validatePerformResult, next(), 'possible',
        value => value.appSessionId === action.appSessionId)
    },
    act: async (params, options = {}) => {
      const { action, next, requested, discovery } = prepareAction(params, options)
      if (discovery) await discovery
      const owned = (value: Wire.ActionResult) => value.observation.status === 'unavailable' ||
        value.observation.snapshot.appSessionId === action.appSessionId
      const receipt = requested && deliverySupported
        ? await connection.request('actWithDelivery', action, validators.validateActionDeliveryResult,
            next(), 'possible', value => value.appSessionId === action.appSessionId && owned(value.result))
        : { result: await connection.request('act', action, validators.validateActionResult, next(), 'possible', owned) }
      const { result } = receipt
      return {
        status: result.status,
        ...('delivery' in receipt && { delivery: receipt.delivery }),
        observation:
          result.observation.status === 'available'
            ? {
                status: 'available',
                snapshot: decodeSnapshot(result.observation.snapshot)
              }
            : result.observation
      }
    },
    onClosed: (listener) => connection.onClosed(listener),
    close: () => connection.close()
  }
}

export const ComputerUse = {
  async start(
    options: StartOptions = {},
    callOptions: CallOptions = {}
  ): Promise<ComputerUseClient> {
    checkOptions(callOptions)
    if (options.taskOptions !== undefined) input(options.taskOptions, validators.validateTaskOptions)
    const taskOptions = structuredClone(options.taskOptions)
    const executable = await resolveRuntimePath(options.runtimePath)
    checkOptions(callOptions)
    const sessionId = randomUUID()
    const connection = new RuntimeConnection(
      launchRuntime(executable, sessionId),
      sessionId,
      taskOptions?.lockedUse || taskOptions?.virtualDisplay ? 15_000 : 2_000
    )
    return connectClient(connection, sessionId, callOptions, taskOptions)
  }
}
