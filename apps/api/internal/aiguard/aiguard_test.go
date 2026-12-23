package aiguard

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"xpanel/apps/api/internal/aiscan"
)

func TestRedact(t *testing.T) {
	for in, hidden := range map[string]string{
		"POST /login?user=a&password=hunter22&x=1":                               "hunter22",
		"Cookie: a=1; PHPSESSID=deadbeef":                                        "deadbeef",
		"Authorization: Bearer abc.def":                                          "abc.def",
		"mysql -u root -pS3cretPw":                                               "S3cretPw",
		"mysqldump --password=S3cretPw db":                                       "S3cretPw",
		"define('DB_PASSWORD', 'S3cretPw');":                                     "S3cretPw",
		"$cfg['db_pass'] = 'S3cretPw';":                                          "S3cretPw",
		"postgres://u:S3cretPw@h/db":                                             "S3cretPw",
		"key sk-ant-" + "api03-abcdefghijklmnopqrst":                             "abcdefghijklmnop",
		`{"token":"S3cretPw"}`:                                                   "S3cretPw",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIabc\n-----END RSA PRIVATE KEY-----": "MIIabc",
	} {
		if got := Redact(in); strings.Contains(got, hidden) {
			t.Errorf("not hidden: %s", got)
		}
	}
	for _, keep := range []string{"GET /wp-login.php 404", "/home/shop/www/up/x.php", "Failed password for root from 1.2.3.4 port 5 ssh2", "php -o stratum+tcp://p:3333"} {
		if Redact(keep) != keep {
			t.Errorf("changed: %s", Redact(keep))
		}
	}
}

func TestParse(t *testing.T) {
	good := `{"type":"x","verdict":"attack","severity":"high","confidence":7,"summary":"s","entry_point":"","timeline":[],
		"actions":[{"kind":"run_command","target":"id","reason":""},{"kind":"ban_ip","target":"1.2.3.4","reason":"r"}],"recommendations":[""],
		"queries":[{"kind":"read_file","target":"/etc/shadow"},{"kind":"logins","target":""}]}`
	r, err := parse(good)
	if err != nil || r.Confidence != 1 || len(r.Actions) != 1 || len(r.Queries) != 1 || len(r.Recommendations) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []string{"", "sorry", `{"verdict":"attack"}`, `{"verdict":"x","severity":"high","summary":"s"}`} {
		if _, err := parse(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

const answer = `{"type":"t","verdict":"attack","severity":"high","confidence":0.9,"summary":"s","entry_point":"","timeline":[],"actions":[],"recommendations":[],"queries":[]}`
const wants = `{"type":"t","verdict":"unclear","severity":"high","confidence":0.1,"summary":"s","entry_point":"","timeline":[],"actions":[],"recommendations":[],"queries":[{"kind":"logins","target":"1.2.3.4"}]}`

func TestInvestigate(t *testing.T) {
	var bodies []string
	reply, stop := "", "end_turn"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		text := reply
		if text == "" {
			if text = wants; len(bodies) > 1 {
				text = answer
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": text}}},
				"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "m", "type": "message", "role": "assistant", "model": "x", "stop_reason": stop,
			"content": []any{map[string]any{"type": "thinking", "thinking": "", "signature": "s"}, map[string]any{"type": "text", "text": text}},
			"usage":   map[string]any{"input_tokens": 10, "output_tokens": 5}})
	}))
	defer ts.Close()
	ClaudeEndpoint, aiscan.Endpoint = ts.URL, ts.URL
	for p, models := range Models {
		bodies, reply = nil, ""
		asked := 0
		r, u, err := Investigate(t.Context(), p, "k", models[0], "log: password=hunter22", func(q Query) string { asked++; return "from 1.2.3.4" })
		if err != nil || r.Verdict != "attack" || u.Calls != 2 || u.Input != 20 || u.Output != 10 || asked != 1 {
			t.Fatalf("%s: %+v %+v %v asked=%d", p, r, u, err, asked)
		}
		if strings.Contains(strings.Join(bodies, ""), "hunter22") || !strings.Contains(bodies[1], "from 1.2.3.4") {
			t.Fatalf("%s: wrong content sent", p)
		}
		// A model that never stops asking is stopped.
		bodies, reply = nil, wants
		if r, u, err := Investigate(t.Context(), p, "k", models[0], "x", func(Query) string { return "" }); err != nil || u.Calls != maxRounds || r.Queries != nil {
			t.Fatalf("%s: %+v %v", p, u, err)
		}
	}
	stop = "refusal"
	if _, _, err := Investigate(t.Context(), Claude, "k", Models[Claude][0], "x", nil); err == nil || !strings.Contains(err.Error(), "từ chối") {
		t.Fatal(err)
	}
}
