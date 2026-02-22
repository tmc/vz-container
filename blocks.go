// blocks.go - Dispatch queue and run loop support for VM operations.
//
// This file now delegates to vmkit for all dispatch/runloop/completion
// infrastructure. Local wrappers are kept for compatibility with existing
// callsites in this package.
package main

import (
	"github.com/tmc/appledocs/generated/dispatch"
	"github.com/tmc/appledocs/generated/objc"
	"github.com/tmc/vzkit"
)

// DISPATCH_TIME_FOREVER is the constant for waiting forever.
const DISPATCH_TIME_FOREVER = dispatch.TimeForever

// runRunLoopOnce runs the main run loop briefly to process pending callbacks.
func runRunLoopOnce() {
	vzkit.RunRunLoopOnce()
}

// runMainRunLoopUntilDone runs the main run loop until the done flag is set.
func runMainRunLoopUntilDone(done *bool) {
	vzkit.RunRunLoopUntilDone(func() bool { return *done }, nil)
}

// ErrorCompletionHandler delegates to vzkit.ErrorCompletionHandler.
type ErrorCompletionHandler = vzkit.ErrorCompletionHandler

// NewErrorCompletionHandler creates a completion handler for error-only callbacks.
func NewErrorCompletionHandler() *ErrorCompletionHandler {
	return vzkit.NewErrorCompletionHandler()
}

// extractNSErrorMessage extracts the error message from an NSError immediately.
func extractNSErrorMessage(nsError objc.ID) string {
	return vzkit.ExtractNSErrorMessage(nsError)
}
