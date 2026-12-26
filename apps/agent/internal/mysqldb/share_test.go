package mysqldb

import (
	"testing"

	"xpanel/pkg/agentproto"
)

func TestShareSQL(t *testing.T) {
	now := parseLogins("limit\ta_x\tlocalhost\t0\nlimit\ta_x\t127.0.0.1\t0\nlimit\tb_y\tlocalhost\t80\nlimit\tb_y\t127.0.0.1\t80\n" +
		"limit\troot\tlocalhost\t0\nused\ta_x\tlocalhost\t5\nused\tunauthenticated user\tconnecting host\t90\nbroken\n")
	users := []agentproto.DBShareUser{{Owner: "a", User: "a_x"}, {Owner: "b", User: "b_y"}, {Owner: "c", User: "c_gone"}}
	want := "ALTER USER IF EXISTS 'a_x'@'localhost' WITH MAX_USER_CONNECTIONS 80;\n" +
		"ALTER USER IF EXISTS 'a_x'@'127.0.0.1' WITH MAX_USER_CONNECTIONS 75;\n"
	if got := shareSQL(users, now, 103); got != want {
		t.Error(got)
	}
	if c := byUser(now)["a_x"]; c.Used != 5 || c.Limit != 0 {
		t.Error(c)
	}
}
