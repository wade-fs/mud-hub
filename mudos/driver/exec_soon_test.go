package driver

import (
	"testing"
	"time"
)

func TestExecSoonGivesUpWaitingButStillRuns(t *testing.T) {
	d := &Driver{}
	if !d.ExecSoon(time.Second, func() {}) {
		t.Fatal("idle driver should run at once")
	}
	release, held, ran := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go d.Exec(func() { close(held); <-release })
	<-held
	if d.ExecSoon(50*time.Millisecond, func() { close(ran) }) {
		t.Fatal("returned true while the lock was held")
	}
	close(release)
	select {
	case <-ran:
	case <-time.After(time.Second):
		t.Fatal("deferred function never ran")
	}
}
