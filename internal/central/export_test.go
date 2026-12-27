package central

import (
	"testing"
	"time"
)

// SetConnectTimeout shortens the limit of the connection check for a test.
func SetConnectTimeout(t *testing.T, d time.Duration) {
	old := connectTimeout
	connectTimeout = d
	t.Cleanup(func() { connectTimeout = old })
}
