package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/magalz/agenda-clubber-lite/internal/domain"
)

// jobLogBuf is a log destination that several goroutines may write.
type jobLogBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (j *jobLogBuf) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.b.Write(p)
}

func (j *jobLogBuf) String() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.b.String()
}

func jobLogger(buf *jobLogBuf) *slog.Logger {
	return slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// runJob runs a loop in a goroutine and reports, through t.Error, a panic that
// escapes it: that keeps a missing recover from taking the test binary down.
// It returns a wait that cancels ctx and waits for the loop to return.
func runJob(t *testing.T, loop func(ctx context.Context)) (wait func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("a panic escaped the loop: %v", r)
			}
		}()
		loop(ctx)
	}()
	wait = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the loop did not return after its context was canceled")
		}
	}
	t.Cleanup(wait)
	return wait
}

func waitJobs(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// panicSessions panics in DeleteExpired on its first call.
type panicSessions struct {
	domain.Sessions
	calls atomic.Int32
}

func (p *panicSessions) DeleteExpired(context.Context, time.Time) (int, error) {
	if p.calls.Add(1) == 1 {
		panic("sessions boom")
	}
	return 0, nil
}

type countTokens struct {
	domain.Tokens
	calls atomic.Int32
}

func (c *countTokens) DeleteExpired(context.Context, time.Time) (int, error) {
	c.calls.Add(1)
	return 0, nil
}

func setJobIntervals(t *testing.T, daily, cleanup time.Duration) {
	t.Helper()
	oldDaily, oldCleanup := dailyInterval, cleanupInterval
	dailyInterval, cleanupInterval = daily, cleanup
	t.Cleanup(func() { dailyInterval, cleanupInterval = oldDaily, oldCleanup })
}

func TestPurgeLoopSurvivesAPanicAndRunsTheNextTick(t *testing.T) {
	setJobIntervals(t, time.Hour, 10*time.Millisecond)
	sessions := &panicSessions{}
	repos := domain.Repos{Sessions: sessions, Tokens: &countTokens{}, Outbox: &fakeOutbox{}, AuditEntries: &fakeAudit{}}
	var logs jobLogBuf
	wait := runJob(t, func(ctx context.Context) { purgeLoop(ctx, jobLogger(&logs), repos) })

	waitJobs(t, "a second purge pass after the panic", func() bool { return sessions.calls.Load() >= 2 })
	wait()

	out := logs.String()
	for _, want := range []string{"level=ERROR", "job=", "panic_type=string", "stack="} {
		if !strings.Contains(out, want) {
			t.Errorf("the log does not contain %q:\n%s", want, out)
		}
	}
}

func stubDaily(t *testing.T, reminders func() (int, error), purge func() (int, error)) {
	t.Helper()
	oldSend, oldPurge := sendPasswordReminders, purgeUnconfirmedSignups
	sendPasswordReminders = func(context.Context, domain.Store, string, time.Time) (int, error) { return reminders() }
	purgeUnconfirmedSignups = func(context.Context, domain.Store, time.Time) (int, error) { return purge() }
	t.Cleanup(func() { sendPasswordReminders, purgeUnconfirmedSignups = oldSend, oldPurge })
}

// A purge that failed on some accounts still purged the others, and returns
// both: the error line carries the count, so the operator sees how many went.
func TestDailyLoopLogsTheCountOfAPartlyFailedPurge(t *testing.T) {
	setJobIntervals(t, time.Hour, time.Hour)
	stubDaily(t,
		func() (int, error) { return 0, nil },
		func() (int, error) { return 7, errors.New("one account failed") })
	var logs jobLogBuf
	wait := runJob(t, func(ctx context.Context) { dailyLoop(ctx, jobLogger(&logs), nil, "") })

	const msg = "daily: unconfirmed signups failed"
	waitJobs(t, "the purge error line", func() bool { return strings.Contains(logs.String(), msg) })
	wait()

	for _, line := range strings.Split(logs.String(), "\n") {
		if !strings.Contains(line, msg) {
			continue
		}
		for _, want := range []string{"level=ERROR", "count=7", "one account failed"} {
			if !strings.Contains(line, want) {
				t.Errorf("the purge error line does not contain %q: %s", want, line)
			}
		}
	}
}

func TestDailyLoopRunsTheOtherStepWhenOneStepPanics(t *testing.T) {
	cases := []struct {
		name                       string
		remindersPanic, purgePanic bool
	}{
		{"reminders panic", true, false},
		{"purge panic", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setJobIntervals(t, 10*time.Millisecond, time.Hour)
			var reminders, purges atomic.Int32
			stubDaily(t,
				func() (int, error) {
					reminders.Add(1)
					if tc.remindersPanic {
						panic("reminders boom")
					}
					return 0, nil
				},
				func() (int, error) {
					purges.Add(1)
					if tc.purgePanic {
						panic("purge boom")
					}
					return 0, nil
				})
			var logs jobLogBuf
			wait := runJob(t, func(ctx context.Context) { dailyLoop(ctx, jobLogger(&logs), nil, "") })

			// Two passes of each step: the panic neither skipped the other step
			// in its pass nor ended the loop.
			waitJobs(t, "two passes of both steps", func() bool { return reminders.Load() >= 2 && purges.Load() >= 2 })
			wait()

			out := logs.String()
			for _, w := range []string{"level=ERROR", "job=", "panic_type=string", "stack="} {
				if !strings.Contains(out, w) {
					t.Errorf("the log does not contain %q:\n%s", w, out)
				}
			}
		})
	}
}

// fakeAudit records the cutoff of the audit-entry cleanup and returns a prepared
// count or error.
type fakeAudit struct {
	domain.AuditEntries
	calls   atomic.Int32
	cutoff  atomic.Pointer[time.Time]
	deleted int
	err     error
}

func (f *fakeAudit) DeleteBefore(_ context.Context, cutoff time.Time) (int, error) {
	f.cutoff.Store(&cutoff)
	f.calls.Add(1)
	return f.deleted, f.err
}

// The cleanup deletes the audit entries older than auditRetentionMonths (12
// calendar months), logs only the count, and a failure of it stops no other step.
func TestPurgeExpiredDeletesTheAuditEntriesOlderThanTwelveMonths(t *testing.T) {
	if auditRetentionMonths != 12 {
		t.Fatalf("auditRetentionMonths = %d, want 12", auditRetentionMonths)
	}
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	audit := &fakeAudit{deleted: 3}
	tokens := &fakeTokens{}
	before := time.Now().UTC()
	purgeExpired(context.Background(), log, domain.Repos{Sessions: &fakeSessions{}, Tokens: tokens, Outbox: &fakeOutbox{}, AuditEntries: audit})
	after := time.Now().UTC()

	if audit.calls.Load() != 1 {
		t.Fatalf("DeleteBefore called %d times, want 1", audit.calls.Load())
	}
	cutoff := *audit.cutoff.Load()
	if lo, hi := before.AddDate(0, -auditRetentionMonths, 0), after.AddDate(0, -auditRetentionMonths, 0); cutoff.Before(lo) || cutoff.After(hi) {
		t.Errorf("cutoff = %v, want now minus 12 months (between %v and %v)", cutoff, lo, hi)
	}
	if want := `level=INFO msg="cleanup: old audit entries removed" count=3`; !strings.Contains(buf.String(), want) {
		t.Errorf("log = %q, want %q", buf.String(), want)
	}

	buf.Reset()
	failing := &fakeAudit{err: errors.New("audit boom")}
	purgeExpired(context.Background(), log, domain.Repos{Sessions: &fakeSessions{}, Tokens: tokens, Outbox: &fakeOutbox{}, AuditEntries: failing})
	if !strings.Contains(buf.String(), "audit boom") || strings.Contains(buf.String(), "old audit entries removed") {
		t.Errorf("log = %q, want the failure logged and no count", buf.String())
	}
	if tokens.calls.Load() != 2 {
		t.Errorf("token purge ran %d times, want 2 (the audit failure stops nothing)", tokens.calls.Load())
	}
}

// A panic value may be formatted from a message (an address, a token): the log
// gets its type and the stack, never the value.
func TestGuardLogsThePanicTypeAndNotTheValue(t *testing.T) {
	var logs jobLogBuf
	ok := guard(jobLogger(&logs), "cleanup", func() {
		panic("send to ana@example.com failed: token-abc123")
	})
	if ok {
		t.Error("guard = true after a panic, want false")
	}
	out := logs.String()
	for _, want := range []string{"level=ERROR", "job=cleanup", "panic_type=string", "stack="} {
		if !strings.Contains(out, want) {
			t.Errorf("the log does not contain %q:\n%s", want, out)
		}
	}
	for _, secret := range []string{"ana@example.com", "token-abc123"} {
		if strings.Contains(out, secret) {
			t.Errorf("the log contains %q, which the panic value carried:\n%s", secret, out)
		}
	}
}

// panicTokens panics in DeleteExpired.
type panicTokens struct{ domain.Tokens }

func (panicTokens) DeleteExpired(context.Context, time.Time) (int, error) { panic("tokens boom") }

// A panic in one cleanup step skips none of the others.
func TestPurgeExpiredRunsTheOtherStepsWhenOneStepPanics(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	sessions := &fakeSessions{}
	outbox := &fakeOutbox{}
	audit := &fakeAudit{deleted: 4}
	purgeExpired(context.Background(), log, domain.Repos{Sessions: sessions, Tokens: panicTokens{}, Outbox: outbox, AuditEntries: audit})

	out := buf.String()
	for _, want := range []string{
		`msg="job panicked"`, "panic_type=string",
		`msg="cleanup: expired sessions removed"`,
		`msg="cleanup: finished emails removed"`,
		`msg="cleanup: old audit entries removed" count=4`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the log does not contain %q:\n%s", want, out)
		}
	}
	if audit.calls.Load() != 1 {
		t.Errorf("DeleteBefore called %d times, want 1", audit.calls.Load())
	}
	if strings.Contains(out, "tokens boom") {
		t.Errorf("the log carries the panic value:\n%s", out)
	}
}
