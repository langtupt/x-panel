package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
)

// Cloudflare Tunnel: one tunnel per create call, their rules at GET
// /debug/tunnels. GET /ready answers like cloudflared's status port.
// POST /debug/cfdown?on=1 makes every Cloudflare call fail.
// POST /debug/cflose?how=slow|lost: the next DNS change is made, but its answer
// comes late or is an error.

type cfError struct {
	status int
	msg    string
}

type cfTunnel struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Config json.RawMessage `json:"config"`
}

var (
	tunnels = map[string]*cfTunnel{}
	cfDown  bool
	cfLose  string // what happens to the answer of the next DNS change

	tunnelSeq int
)

func cfTunnels(cf func(string, func(http.ResponseWriter, *http.Request) any)) {
	const base = "/cf/accounts/acct1/cfd_tunnel"
	one := func(h func(r *http.Request, t *cfTunnel) any) func(http.ResponseWriter, *http.Request) any {
		return func(_ http.ResponseWriter, r *http.Request) any {
			t := tunnels[r.PathValue("id")]
			if t == nil {
				return cfError{404, "tunnel not found"}
			}
			return h(r, t)
		}
	}
	cf("GET "+base, func(http.ResponseWriter, *http.Request) any { return []any{} })
	cf("POST "+base, func(_ http.ResponseWriter, r *http.Request) any {
		var in struct{ Name, Config_src string }
		json.NewDecoder(r.Body).Decode(&in)
		if in.Config_src != "cloudflare" {
			return cfError{400, "config_src"}
		}
		tunnelSeq++
		t := &cfTunnel{ID: fmt.Sprintf("00000000-0000-4000-8000-%012d", tunnelSeq), Name: in.Name, Config: json.RawMessage("null")}
		tunnels[t.ID] = t
		return t
	})
	cf("GET "+base+"/{id}/token", one(func(_ *http.Request, t *cfTunnel) any {
		secret := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
		return base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf(`{"a":"acct1","t":%q,"s":%q}`, t.ID, secret)))
	}))
	cf("GET "+base+"/{id}/configurations", one(func(_ *http.Request, t *cfTunnel) any { return t }))
	cf("PUT "+base+"/{id}/configurations", one(func(r *http.Request, t *cfTunnel) any {
		var in struct{ Config json.RawMessage }
		json.NewDecoder(r.Body).Decode(&in)
		t.Config = in.Config
		return t
	}))
	cf("DELETE "+base+"/{id}/connections", one(func(*http.Request, *cfTunnel) any { return map[string]any{} }))
	cf("DELETE "+base+"/{id}", one(func(_ *http.Request, t *cfTunnel) any {
		delete(tunnels, t.ID)
		return t
	}))
}

func init() {
	http.HandleFunc("GET /debug/tunnels", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		l := []*cfTunnel{}
		for _, t := range tunnels {
			l = append(l, t)
		}
		json.NewEncoder(w).Encode(l)
	})
	http.HandleFunc("POST /debug/cfdown", func(_ http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		cfDown = r.URL.Query().Get("on") == "1"
	})
	http.HandleFunc("POST /debug/cflose", func(_ http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		cfLose = r.URL.Query().Get("how")
	})
	http.HandleFunc("POST /debug/forget-tunnels", func(http.ResponseWriter, *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		clear(tunnels)
	})
	http.HandleFunc("GET /ready", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"status":200,"readyConnections":4,"connectorId":"x"}`)
	})
}
