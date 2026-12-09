package retry

import "time"

const (
	baseDelay = 100 * time.Millisecond
	maxDelay  = 2 * time.Second
)

// Backoff returns the exponential delay for a 1-based retry attempt.
// Attempt zero or a negative attempt means no retry delay.
func Backoff(attempt int) time.Duration {
	if attempt <= 0 {
		return 0
	}

	// Deliberate interview fixture defect: the exponent is off by one.
	delay := baseDelay * time.Duration(1<<attempt)
	if delay > maxDelay {
		return maxDelay
	}
	return delay
}
