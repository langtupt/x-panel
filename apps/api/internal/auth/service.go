// Package auth implements login with short-lived JWT access tokens and
// rotating opaque refresh tokens stored (hashed) in the sessions table.
package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"xpanel/apps/api/internal/users"
)

var (
	ErrInvalidCredentials = errors.New("sai tên đăng nhập hoặc mật khẩu")
	ErrSuspended          = errors.New("tài khoản đã bị khóa")
	ErrExpired            = errors.New("tài khoản hosting đã hết hạn, vui lòng liên hệ quản trị viên để gia hạn")
	ErrTooManyAttempts    = errors.New("đăng nhập sai quá nhiều lần, thử lại sau 15 phút")
	ErrInvalidSession     = errors.New("phiên đăng nhập không hợp lệ")
	ErrRotated            = errors.New("phiên đăng nhập vừa được làm mới")
	ErrTOTPRequired       = errors.New("cần mã xác thực 2 lớp")
	ErrTOTPEnabled        = errors.New("two-factor authentication already enabled")
	ErrTOTPInvalid        = errors.New("mã xác thực 2 lớp không đúng")
)

type Tokens struct {
	Access  string
	Refresh string
}

type Service struct {
	pool    *pgxpool.Pool
	users   *users.Repo
	secret  []byte
	box     secretBox
	limiter *failLimiter
	// Per signed-in user, for the forms that ask for the password again: a
	// stolen session must not be a way to guess it without limit.
	confirm *failLimiter
	// Per account, so guessing from many addresses is limited too. Higher
	// than the per-IP limit: the owner keeps a margin to log in meanwhile.
	accountLimiter *failLimiter

	usedMu    sync.Mutex
	usedCodes map[string]time.Time // "userID:code" -> when it stops being valid
}

func NewService(pool *pgxpool.Pool, repo *users.Repo, secret []byte) *Service {
	return &Service{pool: pool, users: repo, secret: secret, box: newSecretBox(secret),
		limiter: newFailLimiter(10, 15*time.Minute), confirm: newFailLimiter(10, 15*time.Minute), accountLimiter: newFailLimiter(10, 15*time.Minute), usedCodes: map[string]time.Time{}}
}

// checkTOTP verifies the second factor of an account that has it enabled.
func (s *Service) checkTOTP(u *users.User, code string) error {
	if u.TOTPSecret == nil {
		return nil
	}
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if code == "" {
		return ErrTOTPRequired
	}
	secret, err := s.box.open(*u.TOTPSecret)
	if err != nil {
		return err
	}
	if !VerifyTOTP(secret, code, time.Now()) {
		return ErrTOTPInvalid
	}
	// A code works once: one seen over the user's shoulder or replayed from
	// a captured request is refused for the rest of its validity window.
	s.usedMu.Lock()
	defer s.usedMu.Unlock()
	now := time.Now()
	for k, until := range s.usedCodes {
		if now.After(until) {
			delete(s.usedCodes, k)
		}
	}
	key := fmt.Sprintf("%d:%s", u.ID, code)
	if _, used := s.usedCodes[key]; used {
		return ErrTOTPInvalid
	}
	s.usedCodes[key] = now.Add(3 * time.Minute)
	return nil
}

// EnableTOTP stores secret after the user proved their app produces valid codes.
func (s *Service) EnableTOTP(ctx context.Context, u *users.User, secret, code string) ([]string, error) {
	if u.TOTPSecret != nil {
		return nil, ErrTOTPEnabled
	}
	if !VerifyTOTP(secret, code, time.Now()) {
		return nil, ErrTOTPInvalid
	}
	sealed, err := s.box.seal(secret)
	if err != nil {
		return nil, err
	}
	ok, err := s.users.EnableTOTP(ctx, u.ID, sealed)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrTOTPEnabled
	}
	// Shown once to the user: the way back in if the authenticator is lost.
	return s.replaceRecoveryCodes(ctx, u.ID)
}

// DisableTOTP requires the password and a current code.
func (s *Service) DisableTOTP(ctx context.Context, u *users.User, password, code string) error {
	if err := s.confirmBoth(u, password, code); err != nil {
		return err
	}
	if err := s.users.SetTOTP(ctx, u.ID, nil); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM totp_recovery_codes WHERE user_id=$1`, u.ID)
	return err
}

// Impersonate starts a session as target on behalf of actor (permission is
// checked by the caller). The session remembers who started it.
func (s *Service) Impersonate(ctx context.Context, actor, target *users.User, ip, ua string) (Tokens, error) {
	if target.Status != users.StatusActive {
		return Tokens{}, ErrSuspended
	}
	return s.issue(ctx, s.pool, target, actor, ip, ua)
}

// Authenticate resolves an access token to its account and, for a session
// opened with "log in as", the id of who opened it (0 otherwise). Such a
// session lasts only while that person may still manage the account.
func (s *Service) Authenticate(ctx context.Context, token string) (*users.User, int64, error) {
	id, c, err := parseAccess(s.secret, token)
	if err != nil {
		return nil, 0, ErrInvalidSession
	}
	u, err := s.users.ByID(ctx, id)
	if errors.Is(err, users.ErrNotFound) {
		return nil, 0, ErrInvalidSession
	} else if err != nil {
		return nil, 0, err
	}
	if u.Status != users.StatusActive || u.SessionEpoch != c.Epoch {
		return nil, 0, ErrInvalidSession
	}
	if c.Imp != 0 {
		imp, err := s.impersonator(ctx, s.users, c.Imp, u)
		if err != nil {
			return nil, 0, err
		}
		if imp.SessionEpoch != c.ImpEpoch {
			return nil, 0, ErrInvalidSession
		}
	}
	return u, c.Imp, nil
}

// impersonator loads who acts as target, if they still may.
func (s *Service) impersonator(ctx context.Context, repo *users.Repo, id int64, target *users.User) (*users.User, error) {
	imp, err := repo.ByID(ctx, id)
	if errors.Is(err, users.ErrNotFound) {
		return nil, ErrInvalidSession
	} else if err != nil {
		return nil, err
	}
	if imp.Status != users.StatusActive || !users.CanManage(imp, target) {
		return nil, ErrInvalidSession
	}
	return imp, nil
}

func (s *Service) Login(ctx context.Context, username, password, code, ip, ua string) (*users.User, Tokens, error) {
	if s.limiter.Blocked(ip) {
		return nil, Tokens{}, ErrTooManyAttempts
	}
	u, err := s.users.ByUsername(ctx, username)
	if errors.Is(err, users.ErrNotFound) {
		CheckPassword(dummyHash, password)
		s.limiter.Fail(ip)
		return nil, Tokens{}, ErrInvalidCredentials
	}
	if err != nil {
		return nil, Tokens{}, err
	}
	if s.accountLimiter.Blocked(u.Username) {
		s.limiter.Fail(ip)
		return nil, Tokens{}, ErrTooManyAttempts
	}
	if !CheckPassword(u.PasswordHash, password) {
		s.limiter.Fail(ip)
		s.accountLimiter.Fail(u.Username)
		return nil, Tokens{}, ErrInvalidCredentials
	}
	if u.Status != users.StatusActive {
		// Told only after the right password.
		if u.SuspendReason == users.SuspendExpired {
			return nil, Tokens{}, ErrExpired
		}
		return nil, Tokens{}, ErrSuspended
	}
	if err := s.checkTOTP(u, code); err != nil {
		// A lost authenticator: an unused recovery code is accepted instead.
		if errors.Is(err, ErrTOTPInvalid) {
			used, rerr := s.useRecoveryCode(ctx, u, code)
			if rerr != nil {
				return nil, Tokens{}, rerr
			}
			if used {
				u.RecoveryCodeUsed = true
				err = nil
			}
		}
		if err != nil {
			if errors.Is(err, ErrTOTPInvalid) {
				s.limiter.Fail(ip)
				s.accountLimiter.Fail(u.Username)
			}
			return nil, Tokens{}, err
		}
	}
	s.limiter.Reset(ip)
	t, err := s.issue(ctx, s.pool, u, nil, ip, ua)
	return u, t, err
}

// Two browser tabs may refresh with the same token at the same moment: the
// slower one is told to use the cookies the other received (ErrRotated).
const rotationGrace = 30 * time.Second

// Refresh rotates a refresh token. Presenting a token rotated longer ago
// than rotationGrace is treated as theft: every session of who signed in
// with it ends. A token revoked in any other way is just no longer valid.
func (s *Service) Refresh(ctx context.Context, refresh, ip, ua string) (*users.User, Tokens, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, Tokens{}, err
	}
	defer tx.Rollback(ctx)

	var (
		sessID, userID int64
		expires        time.Time
		revoked        *time.Time
		rotated        bool
		impID          *int64
	)
	// Accounts first, then the session: the order RevokeAll locks them in.
	hash := hashRefresh(refresh)
	if _, err := tx.Exec(ctx, `SELECT 1 FROM users u WHERE u.id IN
		(SELECT unnest(ARRAY[user_id, impersonator_id]) FROM sessions WHERE token_hash=$1)
		ORDER BY u.id FOR SHARE OF u`, hash); err != nil {
		return nil, Tokens{}, err
	}
	err = tx.QueryRow(ctx,
		`SELECT id, user_id, expires_at, revoked_at, rotated, impersonator_id FROM sessions WHERE token_hash=$1 FOR UPDATE`,
		hash).Scan(&sessID, &userID, &expires, &revoked, &rotated, &impID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, Tokens{}, ErrInvalidSession
	}
	if err != nil {
		return nil, Tokens{}, err
	}
	if revoked != nil {
		if !rotated {
			return nil, Tokens{}, ErrInvalidSession
		}
		if time.Since(*revoked) < rotationGrace {
			return nil, Tokens{}, ErrRotated
		}
		if err := tx.Rollback(ctx); err != nil {
			return nil, Tokens{}, err
		}
		owner := userID
		if impID != nil {
			owner = *impID
		}
		if err := s.RevokeAll(ctx, owner); err != nil {
			return nil, Tokens{}, err
		}
		return nil, Tokens{}, ErrInvalidSession
	}
	if time.Now().After(expires) {
		return nil, Tokens{}, ErrInvalidSession
	}

	repo := s.users.WithTx(tx)
	u, err := repo.ByID(ctx, userID)
	if err != nil {
		return nil, Tokens{}, err
	}
	if u.Status != users.StatusActive {
		return nil, Tokens{}, ErrSuspended
	}
	var imp *users.User
	if impID != nil {
		if imp, err = s.impersonator(ctx, repo, *impID, u); err != nil {
			return nil, Tokens{}, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at=now(), rotated=true WHERE id=$1`, sessID); err != nil {
		return nil, Tokens{}, err
	}
	t, err := s.issue(ctx, tx, u, imp, ip, ua)
	if err != nil {
		return nil, Tokens{}, err
	}
	return u, t, tx.Commit(ctx)
}

func (s *Service) Logout(ctx context.Context, refresh string) error {
	_, err := s.pool.Exec(ctx, `UPDATE sessions SET revoked_at=now() WHERE token_hash=$1 AND revoked_at IS NULL`, hashRefresh(refresh))
	return err
}

// RevokeAll ends every session of a user at once, e.g. after suspension:
// refresh tokens, access tokens and the sessions they opened as others.
func (s *Service) RevokeAll(ctx context.Context, userID int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET session_epoch=session_epoch+1 WHERE id=$1`, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE sessions SET revoked_at=now()
			WHERE (user_id=$1 OR impersonator_id=$1) AND revoked_at IS NULL`, userID)
		return err
	})
}

// Prune forgets sessions that ended over 30 days ago.
func (s *Service) Prune(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now() - interval '30 days'
		OR revoked_at < now() - interval '30 days'`)
	return err
}

// execer is satisfied by both *pgxpool.Pool and pgx.Tx.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// issue opens a session for u, for imp when somebody acts as u. It fails if
// the sessions of either were revoked after they were loaded.
func (s *Service) issue(ctx context.Context, db execer, u, imp *users.User, ip, ua string) (Tokens, error) {
	now := time.Now()
	access, err := signAccess(s.secret, u, imp, now)
	if err != nil {
		return Tokens{}, err
	}
	refresh, hash, err := newRefresh()
	if err != nil {
		return Tokens{}, err
	}
	if len(ua) > 255 {
		ua = ua[:255]
	}
	ids, epochs := []int64{u.ID}, []int32{int32(u.SessionEpoch)}
	var impID *int64
	if imp != nil {
		impID = &imp.ID
		ids, epochs = append(ids, imp.ID), append(epochs, int32(imp.SessionEpoch))
	}
	tag, err := db.Exec(ctx,
		`WITH cur AS (SELECT u.id FROM users u JOIN unnest($7::bigint[], $8::int[]) w(id, epoch) ON w.id=u.id AND w.epoch=u.session_epoch
			ORDER BY u.id FOR SHARE OF u)
		INSERT INTO sessions (user_id, token_hash, user_agent, ip, expires_at, impersonator_id)
		SELECT $1,$2,$3,$4,$5,$6 WHERE (SELECT count(*) FROM cur) = cardinality($7::bigint[])`,
		u.ID, hash, ua, ip, now.Add(RefreshTTL), impID, ids, epochs)
	if err != nil {
		return Tokens{}, err
	}
	if tag.RowsAffected() == 0 {
		return Tokens{}, ErrInvalidSession
	}
	return Tokens{Access: access, Refresh: refresh}, nil
}

// Reissue starts a fresh session for u (e.g. after a password change revoked all).
func (s *Service) Reissue(ctx context.Context, u *users.User, ip, ua string) (Tokens, error) {
	cur, err := s.users.ByID(ctx, u.ID)
	if err != nil {
		return Tokens{}, err
	}
	return s.issue(ctx, s.pool, cur, nil, ip, ua)
}
