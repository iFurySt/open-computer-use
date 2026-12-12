# Locked Mac with no available broker

Issue #229 reported a file-not-found error when requesting GUI access on a
locked Mac without Locked Use. In `LockedUseConnection.swift`, skip display
preparation when the agent socket is missing. If the socket disappears or
refuses the connection during preparation, report the locked session and
suggest normal unlock or the status command.

`LockedUseDisplayPreflightTests` reproduced both raw socket errors before
the change and verifies hold release, the missing-socket early exit and
propagation of unrelated permission errors. These are injected connection
tests and do not require locking the machine or modifying the installation.
