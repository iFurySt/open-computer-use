# Allow same-UID cross-session clients and reply with denied frames on Broker rejection

When a CLI or MCP client runs in a different BSM audit session from the
console Aqua `AppAgent` (for example over SSH or from a background agent
owned by the same user), `BrokerServer.read` previously rejected the
`SCM_RIGHTS`-forwarded client socket with `client session mismatch` and
silently closed `agent.sock` before reading `.begin`. Because
`LockedUseIPCClient.request` spent ~11 ms re-running full two-pass
`SecCodeCheckValidity` before writing `.begin`, the write hit the already
closed socket and surfaced raw `Error Domain=NSPOSIXErrorDomain Code=32 "Broken pipe"`.

`BrokerForwardedClientPolicy` now admits forwarded client sockets whose
`effective_user_id` matches the admitted `AppAgent` and whose
`audit_session_id > 0`. The `AppAgent` itself remains pinned to the active
console GUI session, and forwarded client descriptors still require full
root-approved code signing validation (`approvals.verifiedPeer(..., role: .client)`,
same UID, Hardened Runtime, and no injection entitlements). When a forwarded
client is rejected after consuming the 1-byte `SCM_RIGHTS` marker, the
Broker logs `forwardedClientRejected`, keeps the stream framing intact, and
returns a structured `LockedUseIPCReply(result: .denied, detail: ...)` to
the follow-up request instead of silently closing the socket.

In addition, `LockedUseIPCClient.request` revalidates the already-admitted
Broker via `broker.revalidated(socket:)` instead of repeating full
`SecCodeCheckValidity` on every RPC, and `LockedUseConnection.acquire` maps
handshake `EPIPE` / `ECONNRESET` errors to a clear diagnostic while
releasing `LockedUseDisplayHold`.

`BrokerTests` (`BrokerServerAdmissionTests`) and
`LockedUseDisplayPreflightTests` cover cross-audit-session admission, UID
and zero-session rejection, real `socketpair` `LOCAL_PEERTOKEN` inspection,
structured `.denied` replies without `EPIPE`, and handshake error mapping.
