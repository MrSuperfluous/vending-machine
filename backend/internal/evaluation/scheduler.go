package evaluation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	_ "time/tzdata"
)

const (
	triggerMidnight = "midnight"
	triggerPeriodic = "periodic"
)

type ScheduleStore interface {
	EnqueueScheduled(context.Context, string, string, time.Time) (bool, error)
}

type SchedulerConfig struct {
	PeriodicEnabled  bool
	PeriodicInterval time.Duration
	DisableMidnight  bool
	FeedbackEnabled  bool
	FeedbackInterval time.Duration
	Location         *time.Location
	Now              func() time.Time
}

type Scheduler struct {
	store  ScheduleStore
	config SchedulerConfig
	wake   func()
	logger *slog.Logger
}

func NewScheduler(store ScheduleStore, config SchedulerConfig, wake func(), logger *slog.Logger) *Scheduler {
	if config.PeriodicInterval <= 0 {
		config.PeriodicInterval = 5 * time.Minute
	}
	if config.FeedbackInterval <= 0 {
		config.FeedbackInterval = 24 * time.Hour
	}
	if config.Location == nil {
		// tzdata is embedded, so the default works without an installed zone database.
		config.Location, _ = time.LoadLocation("Asia/Kolkata")
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	return &Scheduler{store: store, config: config, wake: wake, logger: logger}
}

func (s *Scheduler) Run(ctx context.Context) {
	for ctx.Err() == nil {
		occurrences := s.occurrences(s.config.Now())
		if len(occurrences) == 0 {
			return
		}
		err := s.enqueue(ctx, occurrences)
		if ctx.Err() != nil {
			return
		}
		delay := max(0, nextOccurrence(occurrences).Sub(s.config.Now()))
		if err != nil {
			// Try again within the same bucket when the database is briefly unavailable.
			delay = min(delay, time.Second)
			s.logger.WarnContext(ctx, "evaluation_schedule_retry", "operation", "evaluation.schedule", "outcome", "retry", "error", err)
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// Tick enqueues only the current occurrence for each enabled schedule.
func (s *Scheduler) Tick(ctx context.Context) error {
	return s.enqueue(ctx, s.occurrences(s.config.Now()))
}

type scheduledOccurrence struct {
	kind, key string
	at, next  time.Time
}

func (s *Scheduler) occurrences(now time.Time) []scheduledOccurrence {
	var result []scheduledOccurrence
	if !s.config.DisableMidnight {
		local := now.In(s.config.Location)
		key := "midnight:" + local.Format(time.DateOnly) + ":" + s.config.Location.String()
		result = append(result, scheduledOccurrence{
			triggerMidnight, key, localMidnight(local, 0).UTC(), localMidnight(local, 1).UTC(),
		})
	}
	if s.config.PeriodicEnabled {
		result = append(result, utcOccurrence(triggerPeriodic, now, s.config.PeriodicInterval))
	}
	if s.config.FeedbackEnabled {
		result = append(result, utcOccurrence(triggerFeedback, now, s.config.FeedbackInterval))
	}
	return result
}

func utcOccurrence(kind string, now time.Time, interval time.Duration) scheduledOccurrence {
	at := now.UTC().Truncate(interval)
	return scheduledOccurrence{kind, kind + ":" + at.Format(time.RFC3339Nano), at, at.Add(interval)}
}

func nextOccurrence(occurrences []scheduledOccurrence) time.Time {
	next := occurrences[0].next
	for _, occurrence := range occurrences[1:] {
		if occurrence.next.Before(next) {
			next = occurrence.next
		}
	}
	return next
}

func (s *Scheduler) enqueue(ctx context.Context, occurrences []scheduledOccurrence) error {
	var result error
	for _, occurrence := range occurrences {
		result = errors.Join(result, s.emit(ctx, occurrence.kind, occurrence.key, occurrence.at))
	}
	return result
}

func (s *Scheduler) emit(ctx context.Context, triggerType, key string, scheduledAt time.Time) error {
	started := time.Now()
	created, err := s.store.EnqueueScheduled(ctx, key, triggerType, scheduledAt)
	if err != nil {
		return fmt.Errorf("enqueue %s evaluation: %w", triggerType, err)
	}
	if created {
		if s.wake != nil {
			s.wake()
		}
		s.logger.InfoContext(ctx, "evaluation_scheduled", "operation", "evaluation.schedule",
			"trigger_type", triggerType, "trigger_key", key, "outcome", "queued", "duration_ms", time.Since(started).Milliseconds())
	}
	return nil
}

func localMidnight(day time.Time, offset int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day()+offset, 0, 0, 0, 0, day.Location())
}
