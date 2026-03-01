// blocks.go - Run loop support for VM operations.
//
// Delegates to vzkit for run loop infrastructure.
package main

import (
	"github.com/tmc/apple/x/vzkit"
)

// runRunLoopOnce runs the main run loop briefly to process pending callbacks.
func runRunLoopOnce() {
	vzkit.RunRunLoopOnce()
}
