package mysqldb

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"xpanel/apps/agent/internal/dbshare"
	"xpanel/pkg/agentproto"
	"xpanel/pkg/validate"
)

// keepFree connections are for the panel's own work and backups; MariaDB
// has one more for its administrator.
const keepFree = 3

// login is one MariaDB account: a user has one for each of hosts, and
// MariaDB counts and limits them separately.
type login struct{ used, limit int }

func parseLogins(out string) map[string]login {
	m := map[string]login{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "\t")
		// Clients still logging in are gone or known a moment later. Counted as
		// somebody else's, a burst of them would cut every customer's limit.
		if len(f) != 4 || f[1] == "unauthenticated user" {
			continue
		}
		n, err := strconv.Atoi(f[3])
		if err != nil {
			continue
		}
		l := m[f[1]+"@"+f[2]]
		if f[0] == "limit" {
			l.limit = n
		} else {
			l.used = n
		}
		m[f[1]+"@"+f[2]] = l
	}
	return m
}

func logins(ctx context.Context) (map[string]login, error) {
	out, err := query(ctx, `SELECT 'limit', User, Host, max_user_connections FROM mysql.user;
SELECT 'used', USER, SUBSTRING_INDEX(HOST, ':', 1), COUNT(*) FROM information_schema.PROCESSLIST
	WHERE USER NOT IN ('system user', 'event_scheduler') AND ID <> CONNECTION_ID() GROUP BY 2, 3;`)
	if err != nil {
		return nil, err
	}
	return parseLogins(out), nil
}

// Conns returns the connections of every database user.
func Conns(ctx context.Context) (map[string]agentproto.DBConns, error) {
	now, err := logins(ctx)
	if err != nil {
		return nil, err
	}
	return byUser(now), nil
}

func byUser(now map[string]login) map[string]agentproto.DBConns {
	m := map[string]agentproto.DBConns{}
	for name, l := range now {
		user, _, _ := strings.Cut(name, "@")
		c := m[user]
		c.Used += l.used
		c.Limit = max(c.Limit, l.limit)
		m[user] = c
	}
	return m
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
	now, err := logins(ctx)
	if err != nil {
		return err
	}
	total, err := count(ctx, "SELECT @@GLOBAL.max_connections;")
	if err != nil {
		return err
	}
	if sql := shareSQL(users, now, total); sql != "" {
		_, err = query(ctx, sql)
	}
	return err
}

func shareSQL(users []agentproto.DBShareUser, now map[string]login, total int) string {
	conns := byUser(now)
	var list []dbshare.User
	other := 0
	for _, c := range conns {
		other += c.Used
	}
	for _, u := range users {
		// A user missing here is being created or deleted.
		if c, ok := conns[u.User]; ok {
			list = append(list, dbshare.User{Owner: u.Owner, Name: u.User, Used: c.Used})
			other -= c.Used
		}
	}
	limits := dbshare.Limits(list, total-keepFree, other)
	var sql strings.Builder
	for _, u := range list {
		for _, h := range hosts {
			l, ok := now[u.Name+"@"+h]
			if !ok {
				continue
			}
			// What the user holds through the other host counts too.
			want := max(limits[u.Name]-(u.Used-l.used), 1)
			if dbshare.Changed(l.limit, want) {
				fmt.Fprintf(&sql, "ALTER USER IF EXISTS %s WITH MAX_USER_CONNECTIONS %d;\n", account(u.Name, h), want)
			}
		}
	}
	return sql.String()
}
