package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Telegram and Zalo Bot at /tg and /zalo, Cloudflare at /cf (zone
// example.com, token below). GET /debug/messages and /debug/dns show the
// result; POST /debug/dns adds a record.

const cfToken = "cf-test-token-0123456789"

type dnsRecord struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Name     string `json:"name"`
	Content  string `json:"content"`
	TTL      int    `json:"ttl"`
	Priority int    `json:"priority,omitempty"`
	Proxied  bool   `json:"proxied"`
}

var (
	messages []map[string]string
	records  []dnsRecord
	acmeTXT  int // challenge records ever created
)

func addRecord(r dnsRecord) dnsRecord {
	r.ID = id()
	if strings.HasPrefix(r.Name, "_acme-challenge.") {
		acmeTXT++
	}
	records = append(records, r)
	return r
}

func init() {
	bot := func(channel, updates string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			if len(parts) != 3 || !strings.HasSuffix(parts[1], "good_token_good_token_good") {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
				return
			}
			if parts[2] == "getUpdates" {
				fmt.Fprint(w, updates)
				return
			}
			var in map[string]string
			json.NewDecoder(r.Body).Decode(&in)
			mu.Lock()
			messages = append(messages, map[string]string{"channel": channel, "chat": in["chat_id"], "text": in["text"]})
			mu.Unlock()
			fmt.Fprint(w, `{"ok":true,"result":{}}`)
		}
	}
	http.HandleFunc("/tg/", bot("telegram", `{"ok":true,"result":[{"message":{"chat":{"id":777,"first_name":"An"}}}]}`))
	http.HandleFunc("/zalo/", bot("zalo", `{"ok":true,"result":{"message":{"from":{"display_name":"Ted"},"chat":{"id":"6ede9afa66b8","chat_type":"PRIVATE"}}}}`))
	http.HandleFunc("GET /debug/messages", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		json.NewEncoder(w).Encode(messages)
	})
	http.HandleFunc("GET /debug/dns", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"records": records, "acme": acmeTXT})
	})
	http.HandleFunc("POST /debug/dns", func(w http.ResponseWriter, r *http.Request) {
		var in dnsRecord
		json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		defer mu.Unlock()
		addRecord(in)
	})

	cf := func(pattern string, h func(w http.ResponseWriter, r *http.Request) any) {
		http.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+cfToken {
				w.WriteHeader(403)
				fmt.Fprint(w, `{"success":false,"errors":[{"code":9109,"message":"Invalid access token"}],"result":null}`)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"success": true, "errors": []any{}, "result": h(w, r),
				"result_info": map[string]int{"total_pages": 1, "page": 1}})
		})
	}
	cf("GET /cf/zones", func(http.ResponseWriter, *http.Request) any {
		return []map[string]string{{"id": "z1", "name": "example.com", "status": "active"}}
	})
	cf("GET /cf/zones/z1/dns_records", func(_ http.ResponseWriter, r *http.Request) any {
		out := []dnsRecord{}
		for _, rec := range records {
			if rec.Name == r.URL.Query().Get("name") {
				out = append(out, rec)
			}
		}
		return out
	})
	cf("POST /cf/zones/z1/dns_records", func(_ http.ResponseWriter, r *http.Request) any {
		var in dnsRecord
		json.NewDecoder(r.Body).Decode(&in)
		return addRecord(in)
	})
	cf("DELETE /cf/zones/z1/dns_records/{id}", func(_ http.ResponseWriter, r *http.Request) any {
		records = slices.DeleteFunc(records, func(x dnsRecord) bool { return x.ID == r.PathValue("id") })
		return map[string]string{"id": r.PathValue("id")}
	})
	cf("POST /cf/zones/z1/dns_records/batch", func(_ http.ResponseWriter, r *http.Request) any {
		var in struct {
			Deletes []struct{ ID string }
			Posts   []dnsRecord
		}
		json.NewDecoder(r.Body).Decode(&in)
		for _, d := range in.Deletes {
			records = slices.DeleteFunc(records, func(x dnsRecord) bool { return x.ID == d.ID })
		}
		for _, p := range in.Posts {
			addRecord(p)
		}
		return map[string]any{}
	})
}
