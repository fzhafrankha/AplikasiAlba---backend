// Package jobs runs scheduled background work. Each run takes a Redis lock so that with several API
// instances a job executes on only one of them.
package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/robfig/cron/v3"

	"github.com/zhafran/trevora-backend/internal/platform/cache"
	"github.com/zhafran/trevora-backend/internal/platform/logger"
)

type Job struct {
	Name     string
	Schedule string // cron spec, UTC
	Timeout  time.Duration
	Run      func(ctx context.Context) error
}

type Runner struct {
	jobs map[string]Job
	cron *cron.Cron
	rdb  *redis.Client
	log  *slog.Logger
	ctx  context.Context
	stop context.CancelFunc
}

func NewRunner(rdb *redis.Client, log *slog.Logger) *Runner {
	ctx, stop := context.WithCancel(context.Background())
	return &Runner{
		jobs: map[string]Job{},
		cron: cron.New(cron.WithLocation(time.UTC)),
		rdb:  rdb, log: log, ctx: ctx, stop: stop,
	}
}

func (r *Runner) Add(j Job) error {
	if j.Timeout == 0 {
		j.Timeout = 5 * time.Minute
	}
	r.jobs[j.Name] = j
	_, err := r.cron.AddFunc(j.Schedule, func() { r.execute(j) })
	if err != nil {
		return fmt.Errorf("schedule job %s: %w", j.Name, err)
	}
	return nil
}

func (r *Runner) execute(j Job) {
	ctx, cancel := context.WithTimeout(r.ctx, j.Timeout)
	defer cancel()
	release, ok, err := cache.TryLock(ctx, r.rdb, "job:"+j.Name, j.Timeout)
	if err != nil {
		r.log.Error("job lock failed", "job", j.Name, "err", err)
		return
	}
	if !ok {
		return
	}
	defer release()
	l := r.log.With("job", j.Name)
	ctx = logger.WithContext(ctx, l)
	start := time.Now()
	defer func() {
		if p := recover(); p != nil {
			l.Error("job panicked", "panic", fmt.Sprint(p))
		}
	}()
	if err := j.Run(ctx); err != nil {
		l.Error("job failed", "err", err, "duration_ms", time.Since(start).Milliseconds())
		return
	}
	l.Debug("job finished", "duration_ms", time.Since(start).Milliseconds())
}

// RunNow executes a registered job synchronously (tests, manual operations), bypassing the lock.
func (r *Runner) RunNow(ctx context.Context, name string) error {
	j, ok := r.jobs[name]
	if !ok {
		return fmt.Errorf("unknown job %q", name)
	}
	return j.Run(ctx)
}

func (r *Runner) Start() { r.cron.Start() }

// Stop cancels running jobs and waits for them to return.
func (r *Runner) Stop() {
	r.stop()
	<-r.cron.Stop().Done()
}
