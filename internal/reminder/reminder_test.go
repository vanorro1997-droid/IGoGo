package reminder

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSchedule(t *testing.T) {
	leave := time.Date(2026, 8, 1, 0, 7, 0, 0, time.FixedZone("MSK", 3*3600))
	now := leave.Add(-time.Hour)
	events, err := Schedule(now, leave, 15)
	if err != nil || len(events) != 2 || events[0].Kind != "prepare" || events[1].Kind != "leave" ||
		events[0].DueAt.Format(time.RFC3339) != "2026-07-31T20:52:00Z" || !events[1].DueAt.Equal(leave) {
		t.Fatalf("unexpected schedule: %+v, %v", events, err)
	}
	for _, minutes := range []int{0, 60, 1440} {
		got, err := Schedule(now, leave, minutes)
		if err != nil || len(got) != 1 || got[0].Kind != "leave" {
			t.Errorf("%d min: got %+v, %v", minutes, got, err)
		}
	}
	for _, minutes := range []int{-1, 1441} {
		if _, err := Schedule(now, leave, minutes); !errors.Is(err, ErrMinutes) {
			t.Errorf("%d min: got %v", minutes, err)
		}
	}
	if _, err := Schedule(leave, leave, 0); !errors.Is(err, ErrTooLate) {
		t.Errorf("already departed: %v", err)
	}
}

type testQueue struct {
	job  Job
	next time.Time
}

func (q *testQueue) ClaimReminder(_ context.Context, now time.Time) (*Job, error) {
	if q.job.Status != "pending" || now.Before(q.next) {
		return nil, nil
	}
	j := q.job
	j.Status = "processing"
	return &j, nil
}

func (q *testQueue) FinishReminder(_ context.Context, job Job, next time.Time) error {
	q.job, q.next = job, next
	return nil
}

type testSender struct {
	calls []Reminder
	err   error
}

func (s *testSender) Send(ctx context.Context, r Reminder) error {
	s.calls = append(s.calls, r)
	return s.err
}

func TestProcessOnce(t *testing.T) {
	due := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, tc := range []struct {
		name     string
		kind     string
		late     time.Duration
		fail     bool
		status   string
		attempts int
	}{
		{"send once", "leave", 0, false, "sent", 1},
		{"retry limit", "leave", 0, true, "failed", 3},
		{"no late retry", "leave", 115 * time.Second, true, "failed", 1},
		{"stale", "leave", 2 * time.Minute, false, "expired", 0},
		{"already leaving", "prepare", time.Minute, false, "expired", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := new(testSender)
			if tc.fail {
				s.err = errors.New("sender unavailable")
			}
			q := &testQueue{job: Job{
				Reminder: Reminder{Kind: tc.kind, DueAt: due, Status: "pending", DedupeKey: "test-key"},
				LeaveAt:  due.Add(time.Minute),
			}}
			w := NewWorker(q, s)
			now := due.Add(tc.late)
			w.Now = func() time.Time { return now }
			for _, seconds := range []int{0, 4, 5, 19, 20, 90} {
				now = due.Add(tc.late + time.Duration(seconds)*time.Second)
				if err := w.ProcessOnce(t.Context()); err != nil {
					t.Fatal(err)
				}
				if tc.attempts == 3 && seconds < 20 {
					want := 1
					if seconds >= 5 {
						want = 2
					}
					if len(s.calls) != want {
						t.Fatalf("after %ds: got %d attempts, want %d", seconds, len(s.calls), want)
					}
				}
			}
			if q.job.Status != tc.status || q.job.Attempts != tc.attempts || len(s.calls) != tc.attempts {
				t.Fatalf("status=%s attempts=%d calls=%d", q.job.Status, q.job.Attempts, len(s.calls))
			}
			for i, r := range s.calls {
				if r.Status != "processing" || r.DedupeKey != "test-key" || r.Attempts != i+1 {
					t.Errorf("attempt %d: %+v", i+1, r)
				}
			}
		})
	}
}
