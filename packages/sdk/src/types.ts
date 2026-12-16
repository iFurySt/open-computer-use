import type * as Wire from './generated/protocol.js'
import type { ComputerUseError } from './errors.js'

export interface StartOptions {
  /** Complete .app bundle on macOS; executable on Windows/Linux. */
  runtimePath?: string
  /** Opt in to macOS task resources, input gaps or window pointer activity. No system components are installed. */
  taskOptions?: Wire.TaskOptions
}

export interface CallOptions {
  signal?: AbortSignal
  /** Request deadline in milliseconds, excluding bounded cancellation cleanup. Defaults to 30 seconds, or 5 minutes for requestPermissions. */
  timeoutMs?: number
}

export type Screenshot = Omit<Wire.Screenshot, 'dataBase64'> & {
  data: Uint8Array
}
export type Snapshot = Omit<Wire.Snapshot, 'screenshot'> & {
  screenshot:
    | { status: 'available'; image: Screenshot }
    | { status: 'unavailable'; reason: Wire.Failure }
}
export type QueryResult = Omit<Wire.QueryResult, 'snapshot'> & { snapshot: Snapshot }

export interface ActionOptions extends CallOptions {
  /** Request native delivery evidence when supported. Missing evidence never triggers an action retry. */
  includeDelivery?: boolean
}

export type PerformResult = Wire.PerformResult & { delivery?: Wire.InputDelivery }

export interface ActionResult {
  delivery?: Wire.InputDelivery
  status: 'completed'
  observation:
    | { status: 'available'; snapshot: Snapshot }
    | { status: 'unavailable'; reason: Wire.Failure }
}

export interface ClosedEvent {
  cleanup: 'complete' | 'unconfirmed'
  error?: ComputerUseError
}

export interface ComputerUseClient {
  getCapabilities(options?: CallOptions): Promise<Wire.Capabilities>
  getPermissionStatus(options?: CallOptions): Promise<Wire.PermissionStatus>
  requestPermissions(
    input: Wire.PermissionRequest,
    options?: CallOptions
  ): Promise<Wire.PermissionStatus>
  /** Read presentation data without opening, launching or controlling an app. */
  getAppIcon(input: Wire.AppIconInput, options?: CallOptions): Promise<Wire.AppIconResult>
  listApps(options?: CallOptions): Promise<Wire.AppInfo[]>
  resolveAppIdentity(input: Wire.AppIdentityInput, options?: CallOptions): Promise<Wire.AppIdentity>
  resolveApp(input: Wire.ResolveAppInput, options?: CallOptions): Promise<Wire.AppInfo>
  openAppSession(
    input: Wire.OpenAppSessionInput,
    options?: CallOptions
  ): Promise<Wire.AppSession>
  listAppSessions(options?: CallOptions): Promise<Wire.AppSession[]>
  /** Stops automation and waits for native cleanup; does not quit the target app. */
  stopAppSession(
    input: Wire.AppSessionInput,
    options?: CallOptions
  ): Promise<Wire.StopAppSessionResult>
  /** List the eligible windows of an app session without activating them. */
  listWindows(input: Wire.AppSessionInput, options?: CallOptions): Promise<Wire.WindowInfo[]>
  /** Enumerate AX windows without selecting one or invalidating the current snapshot. */
  getWindowInventory(input: Wire.AppSessionInput, options?: CallOptions): Promise<Wire.WindowInventory>
  /** Return one page of controls from a bounded, window-specific AX observation. */
  queryControls(input: Wire.ControlQueryInput, options?: CallOptions): Promise<Wire.ControlPage>
  /** Find controls without taking a screenshot or rendering the full tree. */
  query(input: Wire.QueryInput, options?: CallOptions): Promise<QueryResult>
  getAppState(
    input: Wire.ObserveInput,
    options?: CallOptions & { compactAX?: boolean }
  ): Promise<Snapshot>
  act(input: Wire.Action, options?: ActionOptions): Promise<ActionResult>
  /** Execute without capturing a new observation. Only keyboard actions can reuse the last target snapshot. */
  perform(input: Wire.Action, options?: ActionOptions): Promise<PerformResult>
  /** Subscribing after closure immediately receives the final event. */
  onClosed(listener: (event: ClosedEvent) => void): () => void
  close(): Promise<void>
}
