package oswin

import "time"

// restarts is how long Windows waits before it starts the service again, after the first
// failure of a day, the second and so on; the last one counts for all that follow.
//
// The pauses are short, and stay short, for two reasons. In an open group the agent gives
// DNS back after 5 crashes within 3 minutes (dev-docs/device-agent.md 11.9), and it lives
// to count them only if Windows starts it that often. And while no agent runs, every user
// of the computer can take its port (dev-docs/device-agent.md 12).
var restarts = []time.Duration{time.Second, time.Second, time.Second, time.Second, time.Second, 5 * time.Second}
