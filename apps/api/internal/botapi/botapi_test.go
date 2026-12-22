package botapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf16"
)

const (
	tgTok = "123456789:AAExampleExampleExampleExample_01"
	zaTok = "1234567890:exampleexampleexample"
)

func serve(t *testing.T, ch string, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	old := Endpoints[ch]
	Endpoints[ch] = srv.URL
	t.Cleanup(func() { srv.Close(); Endpoints[ch] = old })
}

func TestValidation(t *testing.T) {
	for _, bad := range []string{"", "abc", "1:x", tgTok + "/../x", tgTok + "?a", tgTok + "\n"} {
		if ValidToken(Telegram, bad) {
			t.Errorf("telegram token accepted: %q", bad)
		}
	}
	if !ValidToken(Telegram, tgTok) || !ValidToken(Zalo, zaTok) || ValidToken(Zalo, "a/b/c/d/e/f/g") || ValidToken("x", tgTok) {
		t.Error("token validation")
	}
	if !ValidChat(Telegram, "-1001234567890") || !ValidChat(Telegram, "@mychannel") || ValidChat(Telegram, "abc") ||
		!ValidChat(Zalo, "6ede9afa66b88fe6d6a9") || ValidChat(Zalo, "a b c d") {
		t.Error("chat validation")
	}
}

func TestSend(t *testing.T) {
	serve(t, Zalo, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bot"+zaTok+"/sendMessage" {
			t.Errorf("path %s", r.URL.Path)
		}
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		if n := len(utf16.Encode([]rune(in["text"]))); n > 2000 || !strings.HasSuffix(in["text"], "…") {
			t.Errorf("text not cut: %d", n)
		}
		w.Write([]byte(`{"ok":true,"result":{"message_id":"1"}}`))
	})
	if err := Send(context.Background(), Zalo, zaTok, "abcd1234", strings.Repeat("🚨é", 1500)); err != nil {
		t.Fatal(err)
	}
}

func TestErrorsNeverShowTheToken(t *testing.T) {
	serve(t, Telegram, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		w.Write([]byte(`{"ok":false,"error_code":400,"description":"bad ` + tgTok + `"}`))
	})
	err := Send(context.Background(), Telegram, tgTok, "1", "x")
	if err == nil || strings.Contains(err.Error(), tgTok) {
		t.Fatalf("got %v", err)
	}
	Endpoints[Telegram] = "http://127.0.0.1:1"
	err = Send(context.Background(), Telegram, tgTok, "1", "x")
	if err == nil || strings.Contains(err.Error(), "AAExample") {
		t.Fatalf("got %v", err)
	}
}

func TestChats(t *testing.T) {
	serve(t, Telegram, func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"ok":true,"result":[{"message":{"chat":{"id":5,"first_name":"An"}}},
			{"message":{"chat":{"id":-100,"title":"Ops"}}},{"message":{"chat":{"id":5,"first_name":"An"}}}]}`))
	})
	got, err := Chats(context.Background(), Telegram, tgTok)
	if err != nil || len(got) != 2 || got[0] != (Chat{"5", "An"}) || got[1] != (Chat{"-100", "Ops"}) {
		t.Fatalf("%v %v", got, err)
	}
	serve(t, Zalo, func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"ok":true,"result":{"event_name":"message.text.received","message":{"from":{"id":"6ede","display_name":"Ted"},"chat":{"id":"6ede9afa","chat_type":"PRIVATE"},"text":"hi"}}}`))
	})
	got, err = Chats(context.Background(), Zalo, zaTok)
	if err != nil || len(got) != 1 || got[0] != (Chat{"6ede9afa", "Ted"}) {
		t.Fatalf("%v %v", got, err)
	}
	serve(t, Zalo, func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`{"ok":false,"error_code":408,"description":"Request timeout"}`))
	})
	if got, err = Chats(context.Background(), Zalo, zaTok); err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
}
