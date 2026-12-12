package jobs_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nexusknox/devvault/internal/jobs"
	"github.com/nexusknox/devvault/internal/testutil"
)

func TestSchedulerRunsRepeatedlyAndStops(t *testing.T) {
	var runs atomic.Int32
	s := jobs.NewScheduler(testutil.DiscardLogger())
	s.Add(jobs.Task{Name: "count", Interval: 10 * time.Millisecond, Run: func(context.Context) error {
		runs.Add(1)
		return nil
	}})

	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	time.Sleep(55 * time.Millisecond)
	cancel()

	done := make(chan struct{})
	go func() { s.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("scheduler did not stop")
	}
	if n := runs.Load(); n < 3 {
		t.Errorf("task ran %d times, want >= 3", n)
	}
}

func TestSchedulerSurvivesErrorsAndPanics(t *testing.T) {
	var runs atomic.Int32
	s := jobs.NewScheduler(testutil.DiscardLogger())
	s.Add(jobs.Task{Name: "flaky", Interval: 5 * time.Millisecond, Run: func(context.Context) error {
		switch runs.Add(1) {
		case 1:
			return errors.New("transient")
		case 2:
			panic("boom")
		}
		return nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	time.Sleep(40 * time.Millisecond)
	cancel()
	s.Wait()
	if runs.Load() < 3 {
		t.Errorf("task stopped after failure; runs = %d", runs.Load())
	}
}

type fakeCleaner struct{ calls atomic.Int32 }

func (f *fakeCleaner) CleanupExpiredSessions(context.Context) (int64, error) {
	f.calls.Add(1)
	return 2, nil
}

func TestSessionCleanupTask(t *testing.T) {
	c := &fakeCleaner{}
	task := jobs.SessionCleanupTask(c, time.Hour, testutil.DiscardLogger())
	if err := task.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.calls.Load() != 1 {
		t.Error("cleaner not called")
	}
}

type fakeExpirer struct{ calls atomic.Int32 }

func (f *fakeExpirer) ExpireInvitations(context.Context) (int64, error) {
	f.calls.Add(1)
	return 2, nil
}

func TestInvitationExpiryTask(t *testing.T) {
	e := &fakeExpirer{}
	task := jobs.InvitationExpiryTask(e, time.Hour, testutil.DiscardLogger())
	if task.Name != "invitation-expiry" || task.Interval != time.Hour {
		t.Errorf("task = %+v", task)
	}
	if err := task.Run(context.Background()); err != nil || e.calls.Load() != 1 {
		t.Errorf("run: %v, calls %d", err, e.calls.Load())
	}
}

type fakeOrphanCleaner struct{ calls atomic.Int32 }

func (f *fakeOrphanCleaner) CleanupOrphanedFiles(context.Context) (int64, error) {
	f.calls.Add(1)
	return 3, nil
}

func TestStorageCleanupTask(t *testing.T) {
	c := &fakeOrphanCleaner{}
	task := jobs.StorageCleanupTask(c, time.Hour, testutil.DiscardLogger())
	if task.Name != "storage-cleanup" || task.Interval != time.Hour {
		t.Errorf("task = %+v", task)
	}
	if err := task.Run(context.Background()); err != nil || c.calls.Load() != 1 {
		t.Errorf("run: %v, calls %d", err, c.calls.Load())
	}
}
