// Package dbshare divides the connections of a database server among the
// customers' databases by what they use. All websites share one server:
// without this, one application with a leak or too large a pool takes every
// connection and all other websites fail.
package dbshare

import "xpanel/pkg/agentproto"

// Min is what a database may always open: the usual size of a pool.
const Min = 10

type User struct {
	Owner string
	Name  string
	Used  int
}

// Limits returns how many connections each user may hold. usable is what
// customers may use of the server, other what unlisted users hold.
//
// A database may use all that is free, except what is kept for the others:
// enough for each to reach a fair amount, at most half. This is done between
// the customers first, then between the databases of one customer, so that
// having many databases gives nobody more room.
func Limits(users []User, usable, other int) map[string]int {
	fair := max(Min, usable/5)
	held := map[string]int{} // by owner
	all := other
	for _, u := range users {
		held[u.Owner] += u.Used
		all += u.Used
	}
	room := func(free, need int) int {
		free = max(free, 0)
		return free - min(free/2, need)
	}
	out := map[string]int{}
	for _, u := range users {
		need := 0
		for o, n := range held {
			if o != u.Owner {
				need += max(fair-n, 0)
			}
		}
		customer := room(usable-(all-held[u.Owner]), need)
		need = 0
		for _, v := range users {
			if v.Owner == u.Owner && v.Name != u.Name {
				need += max(fair-v.Used, 0)
			}
		}
		n := room(customer-(held[u.Owner]-u.Used), need)
		out[u.Name] = max(min(max(n, Min), usable), 1)
	}
	return out
}

// Changed tells whether a limit is worth writing: usage moves all the time.
func Changed(now, want int) bool {
	return now <= 0 || now-want >= 3 || want-now >= 3
}

// ByEngine picks the users of one engine.
func ByEngine(p agentproto.DBShareParams, engine string) []agentproto.DBShareUser {
	var l []agentproto.DBShareUser
	for _, u := range p.Users {
		if u.Engine == engine {
			l = append(l, u)
		}
	}
	return l
}
