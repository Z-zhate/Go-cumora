package workers

import (
	"testing"
	"time"
)

// TestEmailBackoffStepsMonotonic is a unit-level check that the
// backoff curve is non-decreasing and ends before the 7th attempt
// (terminal failure after the 6th step).
func TestEmailBackoffStepsMonotonic(t *testing.T) {
	if len(emailBackoffSteps) != 6 {
		t.Fatalf("backoff steps = %d, want 6 (terminal after 6th)", len(emailBackoffSteps))
	}
	for i := 1; i < len(emailBackoffSteps); i++ {
		if emailBackoffSteps[i] <= emailBackoffSteps[i-1] {
			t.Fatalf("backoff not monotonic at %d: %v <= %v",
				i, emailBackoffSteps[i], emailBackoffSteps[i-1])
		}
	}
	// First step must be 60s, last must be 24h — these are the
	// contract sentinels downstream of trial-sweep / production alerts.
	if emailBackoffSteps[0] != 60*time.Second {
		t.Fatalf("first step = %v, want 60s", emailBackoffSteps[0])
	}
	if emailBackoffSteps[len(emailBackoffSteps)-1] != 24*time.Hour {
		t.Fatalf("last step = %v, want 24h", emailBackoffSteps[len(emailBackoffSteps)-1])
	}
}

// TestNextRetryAtLogic encodes the schedule half of
// email-retry.ts:nextRetryAt so the curve is testable without a live
// database. The function lives here as a small helper that the email
// retry tick uses through the array.
func TestNextRetryAtLogic(t *testing.T) {
	cases := []struct {
		attemptsAfterThis int
		wantNil           bool
		wantApprox        time.Duration
	}{
		{0, false, emailBackoffSteps[0]},
		{1, false, emailBackoffSteps[1]},
		{5, false, emailBackoffSteps[5]},
		{6, true, 0}, // past the cap
		{100, true, 0},
	}
	for _, c := range cases {
		got := nextRetryForAttempts(c.attemptsAfterThis)
		if c.wantNil {
			if got != nil {
				t.Fatalf("attempts=%d: got %v, want nil", c.attemptsAfterThis, *got)
			}
			continue
		}
		if got == nil {
			t.Fatalf("attempts=%d: got nil, want ~%v", c.attemptsAfterThis, c.wantApprox)
		}
		d := got.Sub(time.Now())
		// Within 10% of the target step.
		lo := time.Duration(float64(c.wantApprox) * 0.9)
		hi := time.Duration(float64(c.wantApprox) * 1.1)
		if d < lo || d > hi {
			t.Fatalf("attempts=%d: delta=%v, want ~%v", c.attemptsAfterThis, d, c.wantApprox)
		}
	}
}

func nextRetryForAttempts(attemptsAfterThis int) *time.Time {
	if attemptsAfterThis >= len(emailBackoffSteps) {
		return nil
	}
	t := time.Now().Add(emailBackoffSteps[attemptsAfterThis])
	return &t
}
