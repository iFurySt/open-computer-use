# Retire agent display
- Preserve the workspace and public implementation on local feat branches.
- Remove macOS display creation, placement, configuration and related fixtures. Reject stale placement requests before interacting with apps.
- Check native and Node regressions and review the existing chat preview path. Avoid display changes.

Completed on local main. The full GUI is archived at feat/virtual-display and the public implementation at feat/virtual-display-main. No display creation remains in the runtime or fixtures.
Window screenshots already travel through get_app_state and the JS image output. A live preview needs a host-owned view and update lifecycle. No chat UI is implemented here.
Verification and local proxy limitations are recorded in the task history.
