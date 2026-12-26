package auth

import (
	"testing"
	"time"

	"xpanel/apps/api/internal/users"
)

func TestAccessTokenCarriesEpochs(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	u := &users.User{ID: 7, Role: users.RoleUser, SessionEpoch: 3}
	imp := &users.User{ID: 2, Role: users.RoleAdmin, SessionEpoch: 5}

	tok, err := signAccess(secret, u, nil, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	id, c, err := parseAccess(secret, tok)
	if err != nil || id != 7 || c.Epoch != 3 || c.Imp != 0 || c.ImpEpoch != 0 {
		t.Fatalf("own session: %d %+v %v", id, c, err)
	}
	if tok, err = signAccess(secret, u, imp, time.Now()); err != nil {
		t.Fatal(err)
	}
	id, c, err = parseAccess(secret, tok)
	if err != nil || id != 7 || c.Epoch != 3 || c.Imp != 2 || c.ImpEpoch != 5 {
		t.Fatalf("impersonated session: %d %+v %v", id, c, err)
	}
	if _, _, err := parseAccess([]byte("another secret, also 32 bytes..."), tok); err == nil {
		t.Fatal("wrong secret accepted")
	}
	if old, _ := signAccess(secret, u, nil, time.Now().Add(-24*time.Hour)); old != "" {
		if _, _, err := parseAccess(secret, old); err == nil {
			t.Fatal("expired token accepted")
		}
	}
}
