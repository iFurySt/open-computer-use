# One list of AX errors that prove a write did nothing

#153 added `accessibilityWriteProvesNothingApplied` for text-field focus and row
selection. It lists the same six errors that #181's `clickAttributeWasSet`
spelled out on its own: `.attributeUnsupported`, `.actionUnsupported`,
`.illegalArgument`, `.noValue`, `.notImplemented` and `.invalidUIElement`. While
merging #153 the maintainer review promised to keep that list in one place.

`clickAttributeWasSet` now asks `accessibilityWriteProvesNothingApplied`, so a
future change to which errors count as "nothing applied" reaches both callers.
`clickActionRan` keeps its own cases on purpose: for an action, AppKit can answer
`.attributeUnsupported` after it has already acted (AXConfirm on a table cell
that started editing), so the click chain stops instead of trying another way.

Behaviour is unchanged. `testAccessibilityWriteErrorsThatProveNothingApplied`
and `testClickChainTriesAnotherWayOnlyWhenTheAppRanNothing` cover both helpers;
the full Swift suite and `scripts/ci.sh` pass.
