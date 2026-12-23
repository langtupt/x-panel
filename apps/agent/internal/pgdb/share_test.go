package pgdb

import (
	"testing"

	"xpanel/pkg/agentproto"
)

func TestShareSQL(t *testing.T) {
	now := parseConns("a_x|-1|3\nb_y|79|0\npostgres|-1|1\nbroken\n")
	if now["a_x"].Used != 3 || now["a_x"].Limit != 0 || now["b_y"].Limit != 79 || len(now) != 3 {
		t.Fatal(now)
	}
	users := []agentproto.DBShareUser{{Owner: "a", User: "a_x"}, {Owner: "b", User: "b_y"}, {Owner: "c", User: "c_gone"}}
	if got := shareSQL(users, now, 105); got != "ALTER ROLE \"a_x\" CONNECTION LIMIT 80;\n" {
		t.Error(got)
	}
}
