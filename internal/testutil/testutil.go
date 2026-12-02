// SPDX-License-Identifier: GPL-3.0-or-later

// Package testutil holds the helpers the tests of the packages share.
package testutil

import (
	"os"
	"testing"
)

// SendInterrupt sends SIGINT to this process, the way an operator does
// it. A platform that cannot send an interrupt to itself skips the test.
func SendInterrupt(t *testing.T) {
	t.Helper()
	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatalf("could not find the process: %v", err)
	}
	if err := p.Signal(os.Interrupt); err != nil {
		t.Skipf("this platform cannot send an interrupt to itself: %v", err)
	}
}
