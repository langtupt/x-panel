package cloudflare

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMergeIngress(t *testing.T) {
	const svc = "unix:/x.sock"
	old := []json.RawMessage{
		json.RawMessage(`{"hostname":"gone.example.com","service":"unix:/x.sock"}`),
		json.RawMessage(`{"hostname":"ssh.example.com","service":"ssh://localhost:22","originRequest":{"connectTimeout":9}}`),
		json.RawMessage(`{"hostname":"Shop.example.com","service":"http://localhost:80"}`),
		json.RawMessage(`{"hostname":"shop.example.com","path":"/api","service":"http://localhost:81"}`),
		json.RawMessage(`{"service":"http_status:503"}`),
	}
	got, err := mergeIngress(old, svc, []string{"*.example.com", "shop.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	want := `[{"hostname":"ssh.example.com","service":"ssh://localhost:22","originRequest":{"connectTimeout":9}},` +
		`{"hostname":"shop.example.com","path":"/api","service":"http://localhost:81"},` +
		`{"hostname":"shop.example.com","service":"unix:/x.sock"},{"hostname":"*.example.com","service":"unix:/x.sock"},{"service":"http_status:503"}]`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
	got, _ = mergeIngress(nil, svc, nil)
	if len(got) != 1 || !strings.Contains(string(got[0]), "http_status:404") {
		t.Errorf("empty tunnel: %s", got)
	}
}
