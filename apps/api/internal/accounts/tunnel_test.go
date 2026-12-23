package accounts

import (
	"testing"

	"xpanel/apps/api/internal/cloudflare"
)

func TestDeepName(t *testing.T) {
	for name, want := range map[string]bool{"example.com": false, "www.example.com": false, "a.b.example.com": true, "*.example.com": false, "*.a.example.com": true} {
		if deepName(name, "example.com") != want {
			t.Errorf("%s: want %v", name, want)
		}
	}
	if deepName("www.shop.com.vn", "shop.com.vn") {
		t.Error("www.shop.com.vn is covered")
	}
}

func TestPointsHere(t *testing.T) {
	row := &tunnelRow{tunnelID: "abc"}
	on, off := true, false
	rec := cloudflare.Record{Type: "CNAME", Content: "ABC.cfargotunnel.com", Proxied: &on}
	if !row.pointsHere([]cloudflare.Record{rec}) {
		t.Error("own record not recognised")
	}
	rec.Proxied = &off
	if row.pointsHere([]cloudflare.Record{rec}) || row.pointsHere(nil) {
		t.Error("a name without the proxy does not resolve")
	}
}
