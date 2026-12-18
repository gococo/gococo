package flow

import "runtime"

// getGoroutineID returns the current goroutine's numeric ID using a stack-allocated
// buffer with runtime.Stack. It is 100% portable across all Go versions without unsafe
// struct offsets.
func getGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	// Format: "goroutine 12345 [running]:\n..."
	const prefix = "goroutine "
	if n <= len(prefix) {
		return 0
	}
	var id uint64
	for i := len(prefix); i < n; i++ {
		c := buf[i]
		if c < '0' || c > '9' {
			break
		}
		id = id*10 + uint64(c-'0')
	}
	return id
}
