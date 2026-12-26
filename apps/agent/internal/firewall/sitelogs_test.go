package firewall

import (
	"slices"
	"testing"
)

func TestUnwatched(t *testing.T) {
	list := "Current monitored log file(s):\n|- /var/log/nginx/error.log\n|- /var/log/nginx/xpanel/a.vn.error.log\n`- /var/log/nginx/xpanel/shop.b.vn.error.log\n"
	files := []string{"/var/log/nginx/xpanel/a.vn.error.log", "/var/log/nginx/xpanel/b.vn.error.log", "/var/log/nginx/xpanel/shop.b.vn.error.log"}
	if got := unwatched(list, files); !slices.Equal(got, files[1:2]) {
		t.Error(got)
	}
	if got := unwatched("No file is currently monitored", files); len(got) != 3 {
		t.Error(got)
	}
}
