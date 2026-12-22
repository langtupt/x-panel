package cloudflare

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTXT(t *testing.T) {
	long := "v=DKIM1; p=" + strings.Repeat("A", 600)
	q := QuoteTXT(long)
	if strings.Count(q, `" "`) != 2 || UnquoteTXT(q) != long || UnquoteTXT("plain text") != "plain text" || UnquoteTXT(`"a b"`) != "a b" {
		t.Errorf("got %s", q)
	}
}

func TestZoneOf(t *testing.T) {
	z := []Zone{{Name: "example.com"}, {Name: "sub.example.com"}}
	if ZoneOf(z, "a.sub.example.com").Name != "sub.example.com" || ZoneOf(z, "example.com").Name != "example.com" ||
		ZoneOf(z, "badexample.com") != nil {
		t.Error("zone matching")
	}
}

func TestZonesPagesAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(403)
			w.Write([]byte(`{"success":false,"errors":[{"code":9109,"message":"Invalid access token"}],"result":null}`))
			return
		}
		w.Write([]byte(`{"success":true,"result":[{"id":"` + r.URL.Query().Get("page") + `","name":"x.com"}],"result_info":{"total_pages":2}}`))
	}))
	defer srv.Close()
	old := Endpoint
	Endpoint = srv.URL
	defer func() { Endpoint = old }()
	if z, err := New("good").Zones(context.Background()); err != nil || len(z) != 2 {
		t.Fatalf("%v %v", z, err)
	}
	if _, err := New("secret-token").Zones(context.Background()); err == nil || !strings.Contains(err.Error(), "9109") || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("got %v", err)
	}
}
