//go:build !linux && !darwin

package eval

import "time"

// waitReadable has no cheap readiness check here, so it always says
// "ready" and the read blocks as before: an attach on these systems
// returns to the prompt on the next keystroke after the program exits.
func waitReadable(fd int, timeout time.Duration) (bool, error) {
	return true, nil
}
