package dbshare

import (
	"math/rand/v2"
	"strconv"
	"testing"
)

func TestLimits(t *testing.T) {
	for _, c := range []struct {
		name          string
		users         []User
		usable, other int
		want          map[string]int
	}{
		{"alone: everything", []User{{"a", "a1", 3}}, 100, 0, map[string]int{"a1": 100}},
		{"room is kept for the other", []User{{"a", "a1", 0}, {"b", "b1", 0}}, 100, 0, map[string]int{"a1": 80, "b1": 80}},
		{"a leak at its limit", []User{{"a", "a1", 80}, {"b", "b1", 0}}, 100, 0, map[string]int{"a1": 80, "b1": 20}},
		{"the other grew", []User{{"a", "a1", 80}, {"b", "b1", 20}}, 100, 0, map[string]int{"a1": 80, "b1": 20}},
		{"many idle: half stays free", []User{{"a", "a1", 0}, {"b", "b1", 0}, {"c", "c1", 0}, {"d", "d1", 0}, {"e", "e1", 0}}, 100, 0, map[string]int{"a1": 50}},
		{"websites of one customer", []User{{"a", "a1", 90}, {"a", "a2", 0}}, 100, 0, map[string]int{"a1": 80, "a2": 10}},
		{"many databases give no more", []User{{"a", "a1", 40}, {"a", "a2", 40}, {"b", "b1", 0}}, 100, 0, map[string]int{"a1": 40, "a2": 40, "b1": 20}},
		{"small server", []User{{"a", "a1", 0}, {"b", "b1", 0}}, 27, 0, map[string]int{"a1": 17}},
		{"full: always the minimum", []User{{"a", "a1", 50}, {"b", "b1", 50}, {"c", "c1", 0}}, 100, 0, map[string]int{"c1": 10}},
		{"others count", []User{{"a", "a1", 0}}, 100, 30, map[string]int{"a1": 70}},
		{"tiny", []User{{"a", "a1", 0}}, 5, 0, map[string]int{"a1": 5}},
	} {
		got := Limits(c.users, c.usable, c.other)
		for u, n := range c.want {
			if got[u] != n {
				t.Errorf("%s: %s = %d, want %d", c.name, u, got[u], n)
			}
		}
	}
}

func TestChanged(t *testing.T) {
	if !Changed(0, 10) || !Changed(-1, 10) || Changed(20, 22) || !Changed(20, 17) || !Changed(20, 23) {
		t.Error("threshold")
	}
}

// One customer keeps opening connections in all their databases while the
// others come one after another: each must still get the minimum.
func TestNoOneIsLockedOut(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for round := range 2000 {
		usable := 25 + r.IntN(176)
		var users []User
		for i := range 1 + r.IntN(4) {
			users = append(users, User{Owner: "hog", Name: "hog" + strconv.Itoa(i)})
		}
		hogs := len(users)
		for i := range 1 + r.IntN(3) {
			users = append(users, User{Owner: "c" + strconv.Itoa(i), Name: "c" + strconv.Itoa(i)})
		}
		sum := func() (n int) {
			for _, u := range users {
				n += u.Used
			}
			return
		}
		// The hog takes one connection at a time, limits follow.
		for range 300 {
			l := Limits(users, usable, 0)
			i := r.IntN(hogs)
			if users[i].Used < l[users[i].Name] && sum() < usable {
				users[i].Used++
			}
		}
		for i, u := range users {
			if n := Limits(users, usable, 0)[u.Name]; n < min(Min, usable) || n > usable {
				t.Fatalf("round %d: limit %d of %d for %+v", round, n, usable, users[i])
			}
		}
		// Databases beyond the first of the hog have a minimum of their own.
		if free := usable - sum(); hogs == 1 && free < min(Min*(len(users)-1), usable/2) {
			t.Fatalf("round %d: only %d of %d left: %+v", round, free, usable, users)
		}
	}
}
