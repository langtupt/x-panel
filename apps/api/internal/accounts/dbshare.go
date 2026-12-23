package accounts

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"xpanel/pkg/agentproto"
)

// dbShareEvery is how fast the division of connections follows their use.
const dbShareEvery = 30 * time.Second

// dbShareWake asks RunDBShare to look now.
var dbShareWake = make(chan struct{}, 1)

func (s *Service) wakeDBShare() {
	select {
	case dbShareWake <- struct{}{}:
	default:
	}
}

// RunDBShare keeps the connections of the database servers divided among the
// customers' databases by what each one uses.
func (s *Service) RunDBShare(ctx context.Context) {
	tick := time.NewTicker(dbShareEvery)
	defer tick.Stop()
	last := ""
	for {
		msg := ""
		if err := s.shareDBConns(ctx); err != nil {
			msg = err.Error()
			// Once per problem: a database server may be stopped for long.
			if msg != last && ctx.Err() == nil {
				s.log.Warn("dividing database connections", "err", err)
			}
		}
		last = msg
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-dbShareWake:
		}
	}
}

func (s *Service) shareDBConns(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	rows, err := s.pool.Query(ctx, `SELECT d.engine, u.username, d.db_user FROM databases d JOIN users u ON u.id = d.user_id ORDER BY d.id`)
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (u agentproto.DBShareUser, err error) {
		return u, r.Scan(&u.Engine, &u.Owner, &u.User)
	})
	if err != nil || len(list) == 0 {
		return err
	}
	return s.agent.Call(ctx, agentproto.ActionDBShare, agentproto.DBShareParams{Users: list}, nil)
}
