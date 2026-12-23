package pgdb

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"xpanel/apps/agent/internal/dbshare"
	"xpanel/pkg/agentproto"
	"xpanel/pkg/validate"
)

// keepFree connections are for PostgreSQL's administrator (3) and backups.
const keepFree = 5

func parseConns(out string) map[string]agentproto.DBConns {
	m := map[string]agentproto.DBConns{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "|")
		if len(f) != 3 {
			continue
		}
		limit, err1 := strconv.Atoi(f[1])
		used, err2 := strconv.Atoi(f[2])
		if err1 == nil && err2 == nil {
			m[f[0]] = agentproto.DBConns{Used: used, Limit: max(limit, 0)}
		}
	}
	return m
}

// Conns returns the connections of every database user.
func Conns(ctx context.Context) (map[string]agentproto.DBConns, error) {
	out, err := query(ctx, `SELECT r.rolname || '|' || r.rolconnlimit || '|' || count(a.pid)
		FROM pg_roles r LEFT JOIN pg_stat_activity a ON a.usesysid = r.oid AND a.backend_type = 'client backend'
		GROUP BY r.rolname, r.rolconnlimit;`)
	if err != nil {
		return nil, err
	}
	return parseConns(out), nil
}

// Share gives every customer database its part of the connections. Open
// connections are kept; only new ones above the limit are refused.
func Share(ctx context.Context, users []agentproto.DBShareUser) error {
	for _, u := range users {
		if err := validate.DBName(u.Owner, u.User); err != nil {
			return err
		}
	}
	if len(users) == 0 {
		return nil
	}
	now, err := Conns(ctx)
	if err != nil {
		return err
	}
	out, err := query(ctx, "SHOW max_connections;")
	if err != nil {
		return err
	}
	total, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return fmt.Errorf("max_connections: %w", err)
	}
	if sql := shareSQL(users, now, total); sql != "" {
		_, err = query(ctx, sql)
	}
	return err
}

func shareSQL(users []agentproto.DBShareUser, now map[string]agentproto.DBConns, total int) string {
	var list []dbshare.User
	other := 0
	for _, c := range now {
		other += c.Used
	}
	for _, u := range users {
		// A user missing here is being created or deleted.
		if c, ok := now[u.User]; ok {
			list = append(list, dbshare.User{Owner: u.Owner, Name: u.User, Used: c.Used})
			other -= c.Used
		}
	}
	// The administrator's own connections fit in what is kept free.
	limits := dbshare.Limits(list, total-keepFree, max(other-keepFree, 0))
	var sql strings.Builder
	for _, u := range list {
		if want := limits[u.Name]; dbshare.Changed(now[u.Name].Limit, want) {
			fmt.Fprintf(&sql, "ALTER ROLE %s CONNECTION LIMIT %d;\n", ident(u.Name), want)
		}
	}
	return sql.String()
}
