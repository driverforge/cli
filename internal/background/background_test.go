package background

import (
	"testing"
	"time"
)

func TestWaitReturnsWhenWorkFinishes(t *testing.T) {
	Go(func() {})
	if !Wait(time.Second) {
		t.Fatal("Wait timed out on finished work")
	}
}

func TestWaitDoesNotOutlastGraceOnHungWork(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	Go(func() { <-release }) // a server that never answers

	start := time.Now()
	if Wait(50 * time.Millisecond) {
		t.Fatal("Wait reported hung work as finished")
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("Wait took %v, want about the grace period", d)
	}
}
