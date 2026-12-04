// Package background tracks best-effort network work started during a command
// (the update check, telemetry) so process exit can give it a moment to finish
// without ever waiting on it.
package background

import (
	"sync"
	"time"
)

// Grace is how long exit waits for in-flight work. Short enough that no command
// feels slower; a request that has not finished by then is abandoned.
const Grace = 50 * time.Millisecond

var (
	mu      sync.Mutex
	running int
	// idle is closed when running returns to zero. It is replaced on the next
	// Go, so Wait can be abandoned on timeout and Go can start again without
	// the reuse hazards of a sync.WaitGroup.
	idle chan struct{}
)

// Go runs fn in a goroutine that Wait will account for. fn must bound its own
// network time; Wait never cancels it.
func Go(fn func()) {
	mu.Lock()
	if running == 0 {
		idle = make(chan struct{})
	}
	running++
	mu.Unlock()
	go func() {
		defer finish()
		fn()
	}()
}

func finish() {
	mu.Lock()
	defer mu.Unlock()
	if running--; running == 0 {
		close(idle)
	}
}

// Wait blocks until all work started with Go has finished or grace elapses,
// whichever comes first, and reports whether everything finished.
func Wait(grace time.Duration) bool {
	mu.Lock()
	if running == 0 {
		mu.Unlock()
		return true
	}
	done := idle
	mu.Unlock()
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-t.C:
		return false
	}
}
