export { ComputerUse } from './computer-use.js'
export { ComputerUseError } from './errors.js'
export type {
  ActionOptions,
  ActionResult,
  PerformResult,
  QueryResult,
  CallOptions,
  ClosedEvent,
  ComputerUseClient,
  Screenshot,
  Snapshot,
  StartOptions
} from './types.js'
export type {
  Action,
  ActionKind,
  InputDelivery,
  AppInfo,
  AppIconInput,
  AppIconResult,
  AppIdentity,
  AppIdentityInput,
  ResolveAppInput,
  AppSession,
  AppSessionInput,
  OpenAppSessionInput,
  StopAppSessionResult,
  Capabilities,
  Capability,
  Effect,
  Element,
  ErrorCode,
  Failure,
  ObserveInput,
  QueryInput,
  CaptureOptions,
  TaskOptions,
  Permission,
  PermissionRequest,
  PermissionStatus,
  Point,
  Rect,
  ControlMatch,
  ControlSelector,
  ControlQueryInput,
  ControlPage,
  ControlCursor,
  WindowList,
  WindowInventory,
  WindowInfo
} from './generated/protocol.js'
export { createLocator, verifyWindow, waitForWindow } from './locator.js'
export type {
  ActionAssessment,
  CommitEvidence,
  TextEditExpectation,
  WindowCondition,
  ControlExpectation,
  ControlLocator,
  ControlQueryResult,
  LocatorAction,
  Verification,
  WaitOptions,
  WindowTarget
} from './locator.js'
export { createAXObserver, applyAXDelta } from './ax-observer.js'
export type { AXDelta, AXObserver, AXRevision, AXUpdate, AXView } from './ax-observer.js'
export { createDesktopCoordinator } from './desktop-coordinator.js'
export type { CoordinatedClient, DesktopCoordinator, WindowActivity } from './desktop-coordinator.js'
