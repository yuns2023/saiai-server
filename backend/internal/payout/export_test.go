package payout

// SetTestHooks installs test-only hooks: after a claim commits, after the
// in-memory signature exists, and after the persist transaction commits.
func SetTestHooks(e *Engine, afterClaim, afterSign func(), afterPersist func() error) {
	e.hookAfterClaim, e.hookAfterSign, e.hookAfterPersist = afterClaim, afterSign, afterPersist
}

// SetSendHook runs between MarkBroadcasting and the gated send.
func SetSendHook(e *Engine, h func(requestID, attemptID int64)) { e.hookBeforeSend = h }

// SetFreezeErrHook makes every freeze write fail with the hook's error.
func SetFreezeErrHook(e *Engine, h func() error) { e.hookFreezeErr = h }
