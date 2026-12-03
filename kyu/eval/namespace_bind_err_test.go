package eval

import (
	"strings"
	"testing"
)

// bind with a failed dial(...) as its source reports dial's own reason.
func TestBindReportsWhyItsSourceFailed(t *testing.T) {
	env, _ := jobsEnvWithManager(t)
	err := runEnvErr(t, `bind dial("/nonexistent/9sh-test.sock"), /n/x`, env)
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "dial:") || strings.Contains(err.Error(), "got error") {
		t.Fatalf("error %q should carry dial's own message", err)
	}
}
