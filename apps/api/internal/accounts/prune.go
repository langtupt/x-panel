package accounts

import (
	"context"
	"time"
)

// RunPrune deletes records nobody looks at any more, once a day: ended
// sessions after 30 days, finished tasks with their logs after 90. The audit
// log is kept.
func (s *Service) RunPrune(ctx context.Context) {
	tick := time.NewTicker(24 * time.Hour)
	defer tick.Stop()
	for {
		if err := s.auth.Prune(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("prune sessions", "err", err)
		}
		if err := s.tasks.Prune(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("prune tasks", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
