package delivery

import (
	"context"
	"testing"
	"time"
)

// A restart whose run before hasn't ended yet (a read stuck on a stalled
// mount) waits for it without the delivery's lock, so the watchdog and the
// other requests go on, and isn't taken for a failed run meanwhile; it
// starts no second ffmpeg into the folder before the first has ended.
func TestRestartWaitsForTheRunBeforeUnlocked(t *testing.T) {
	m, o := ffmpegSetup(t)
	ff, _ := fakeFFmpeg(t)
	m.FFmpeg = ff
	o.Video = &VideoOrder{Copy: true}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	m.mu.Lock()
	d := m.runs[made.ID]
	m.mu.Unlock()
	// The run's end, held back.
	d.mu.Lock()
	ended := d.exited
	stuck := make(chan struct{})
	d.exited = stuck
	d.mu.Unlock()
	<-ended

	done := make(chan error, 1)
	go func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		done <- d.run(context.Background(), 5)
	}()
	time.Sleep(200 * time.Millisecond)
	if !d.mu.TryLock() {
		t.Fatal("the lock is held while the run before ends")
	}
	if d.cmd != nil {
		t.Error("a run started before the one before ended")
	}
	if d.failed() {
		t.Error("taken for a failed run while the next starts")
	}
	d.mu.Unlock()
	close(stuck)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the restart never started")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cmd == nil || d.runStart != 5 {
		t.Errorf("run from %d (%v)", d.runStart, d.cmd)
	}
}

// A restart that didn't get to start its run (its request gone while the
// run before ended, or ffmpeg not started) leaves the delivery with no run
// and none about to: the next read starts one, rather than take the
// delivery for a failed run (a download's conversion would end on it).
func TestNoRunIsStartedAgain(t *testing.T) {
	m, o := ffmpegSetup(t)
	ff, pids := fakeFFmpeg(t)
	m.FFmpeg = ff
	o.Video = &VideoOrder{Copy: true}
	made, err := m.Start(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Stop(context.Background(), made.ID)
	m.mu.Lock()
	d := m.runs[made.ID]
	m.mu.Unlock()
	// A restart's request gone while the run before ended: that run
	// killed, none started after it.
	d.mu.Lock()
	d.kill()
	dying := d.dying
	d.mu.Unlock()
	<-dying
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err = m.Segment(ctx, made.ID, "1.ts")
	if rf := AsRefusal(err); rf != nil && rf.Why == "maker-failed" {
		t.Fatalf("a read with no run taken for a failed run: %v", err)
	}
	if live := alive(t, pids); len(live) != 1 {
		t.Errorf("runs alive after the read: %v", live)
	}
}
