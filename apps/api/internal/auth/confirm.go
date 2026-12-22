package auth

import (
	"errors"
	"strconv"

	"xpanel/apps/api/internal/users"
)

// confirmed runs check (a password or code entered again by a signed-in
// user) unless the user has failed too often.
func (s *Service) confirmed(u *users.User, check func() error) error {
	key := strconv.FormatInt(u.ID, 10)
	if s.confirm.Blocked(key) {
		return ErrTooManyAttempts
	}
	err := check()
	if errors.Is(err, ErrInvalidCredentials) || errors.Is(err, ErrTOTPInvalid) {
		s.confirm.Fail(key)
	}
	return err
}

// ConfirmPassword checks the signed-in user's current password.
func (s *Service) ConfirmPassword(u *users.User, password string) error {
	return s.confirmed(u, func() error {
		if !CheckPassword(u.PasswordHash, password) {
			return ErrInvalidCredentials
		}
		return nil
	})
}

// confirmBoth checks the password and a current authenticator code.
func (s *Service) confirmBoth(u *users.User, password, code string) error {
	return s.confirmed(u, func() error {
		if !CheckPassword(u.PasswordHash, password) {
			return ErrInvalidCredentials
		}
		err := s.checkTOTP(u, code)
		if errors.Is(err, ErrTOTPRequired) {
			return ErrTOTPInvalid
		}
		return err
	})
}
