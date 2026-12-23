package agentproto

import "testing"

func TestRaiseHTTPLimits(t *testing.T) {
	for in, want := range map[[3]int][3]int{
		{30, 100, 100}:  {100, 300, 300}, // old defaults
		{30, 300, 100}:  {100, 300, 300}, // burst raised by hand
		{200, 500, 400}: {200, 500, 400},
		{10, 100, 100}:  {10, 100, 100}, // made tighter
		{30, 0, 100}:    {30, 0, 100},
		{30, 100, 50}:   {30, 100, 50},
		{0, 100, 100}:   {0, 100, 300}, // off stays off
		{30, 100, 0}:    {100, 300, 0},
		{0, 0, 0}:       {0, 0, 0},
	} {
		c := FirewallConfig{HTTPRate: in[0], HTTPBurst: in[1], HTTPConn: in[2]}
		if got := c.RaiseHTTPLimits().HTTPLimits(); got != want {
			t.Errorf("%v: got %v, want %v", in, got, want)
		}
	}
}
