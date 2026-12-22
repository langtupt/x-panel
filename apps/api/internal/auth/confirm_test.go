package auth

import (
	"errors"
	"testing"
	"time"

	"xpanel/apps/api/internal/users"
)

func TestConfirmPasswordIsLimited(t *testing.T) {
	hash, err := HashPassword("Correct12345")
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{confirm: newFailLimiter(3, time.Minute)}
	u, other := &users.User{ID: 1, PasswordHash: hash}, &users.User{ID: 2, PasswordHash: hash}
	for i := 0; i < 3; i++ {
		if err := s.ConfirmPassword(u, "wrong"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatal(err)
		}
	}
	if err := s.ConfirmPassword(u, "Correct12345"); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("not limited: %v", err)
	}
	if err := s.ConfirmPassword(other, "Correct12345"); err != nil {
		t.Fatalf("another user is affected: %v", err)
	}
}
