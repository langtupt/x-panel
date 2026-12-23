package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
)

// Fake models for guard.sh, in Claude's and OpenAI's formats. The answer is
// whatever the suite wrote to /tmp/guard-ai.json (or, once, to
// /tmp/guard-ai-first.json); what was sent is appended to /tmp/guard-ai.log.
// "DOWN" answers with an error, "REFUSE" refuses.
const benign = `{"type":"Kiểm tra","verdict":"unclear","severity":"low","confidence":0.2,"summary":"Chưa đủ thông tin.","entry_point":"","timeline":[],"actions":[],"recommendations":[],"queries":[]}`

func guardAnswer(body string) string {
	if f, err := os.OpenFile("/tmp/guard-ai.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.WriteString(body + "\n")
		f.Close()
	}
	if b, err := os.ReadFile("/tmp/guard-ai-first.json"); err == nil {
		_ = os.Remove("/tmp/guard-ai-first.json")
		return strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile("/tmp/guard-ai.json"); err == nil {
		return strings.TrimSpace(string(b))
	}
	return benign
}

func init() {
	http.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		text, stop := guardAnswer(string(b)), "end_turn"
		switch {
		case strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")+r.Header.Get("X-Api-Key") != "sk-ant-"+"guard-test-key-01234":
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`))
			return
		case text == "DOWN":
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"fake outage"}}`))
			return
		case text == "REFUSE":
			text, stop = "", "refusal"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-opus-5-6",
			"stop_reason": stop, "content": []any{map[string]any{"type": "text", "text": text}},
			"usage": map[string]any{"input_tokens": 1000, "output_tokens": 200}})
	})
}
