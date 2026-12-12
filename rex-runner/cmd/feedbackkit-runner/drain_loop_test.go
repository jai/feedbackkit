package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestInboxDrainsProgressIndependentlyAndStopOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var slow, ready int
		wait := startInboxDrains(ctx, func() {
			slow++
			<-ctx.Done()
		}, func() { ready++ })
		synctest.Wait()
		time.Sleep(16 * time.Second)
		synctest.Wait()
		if slow != 1 || ready != 3 {
			t.Errorf("blocked inbox ran %d times, ready inbox ran %d times, want 1 and 3", slow, ready)
		}
		cancel()
		wait()
		time.Sleep(6 * time.Second)
		synctest.Wait()
		if slow != 1 || ready != 3 {
			t.Errorf("ran after cancellation: blocked=%d ready=%d", slow, ready)
		}
	})
}
