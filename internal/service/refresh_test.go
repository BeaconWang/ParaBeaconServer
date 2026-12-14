package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/parabeacon/server/internal/model"
	"github.com/parabeacon/server/pkg/utils"
)

type memoryRefreshTokens struct {
	byHash map[string]*model.RefreshToken
}

func newMemoryRefreshTokens() *memoryRefreshTokens {
	return &memoryRefreshTokens{byHash: make(map[string]*model.RefreshToken)}
}

func (r *memoryRefreshTokens) CreateSession(_ context.Context, token *model.RefreshToken) error {
	if token.ID == uuid.Nil {
		token.ID = uuid.New()
	}
	r.byHash[token.TokenHash] = token
	return nil
}

func (r *memoryRefreshTokens) Rotate(_ context.Context, tokenHash string, now time.Time, replacement *model.RefreshToken) (uuid.UUID, error) {
	current, ok := r.byHash[tokenHash]
	if !ok || current.RevokedAt != nil || (current.ExpiresAt != nil && !current.ExpiresAt.After(now)) {
		return uuid.Nil, ErrInvalidRefresh
	}
	revokedAt := now
	current.RevokedAt = &revokedAt
	replacement.UserID = current.UserID
	if replacement.ID == uuid.Nil {
		replacement.ID = uuid.New()
	}
	r.byHash[replacement.TokenHash] = replacement
	return current.UserID, nil
}

func (r *memoryRefreshTokens) Revoke(_ context.Context, tokenHash string, now time.Time) error {
	if current, ok := r.byHash[tokenHash]; ok && current.RevokedAt == nil {
		current.RevokedAt = &now
	}
	return nil
}

func (r *memoryRefreshTokens) RevokeOtherSessions(_ context.Context, userID, keepSessionID uuid.UUID, now time.Time) (int64, error) {
	var revoked int64
	for _, current := range r.byHash {
		if current.UserID != userID || current.ID == keepSessionID || current.RevokedAt != nil {
			continue
		}
		revokedAt := now
		current.RevokedAt = &revokedAt
		revoked++
	}
	return revoked, nil
}

func (r *memoryRefreshTokens) IsActiveSession(_ context.Context, sessionID, userID uuid.UUID, now time.Time) (bool, error) {
	for _, token := range r.byHash {
		if token.ID == sessionID && token.UserID == userID && token.RevokedAt == nil &&
			(token.ExpiresAt == nil || token.ExpiresAt.After(now)) {
			return true, nil
		}
	}
	return false, nil
}

func TestAuthServiceRotatesPersistentRefreshTokens(t *testing.T) {
	ctx := context.Background()
	users := newMemoryUsers()
	refreshTokens := newMemoryRefreshTokens()
	tokens := utils.NewTokenManager("0123456789abcdef0123456789abcdef", "test-issuer", time.Minute)
	auth := NewAuthService(users, tokens, refreshTokens)
	user, err := auth.Register(ctx, "refresh_pilot", "", "unique-passphrase")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	login, err := auth.Login(ctx, "refresh_pilot", "unique-passphrase")
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	if login.RefreshToken == "" || login.RefreshExpiresAt != nil {
		t.Fatal("login did not issue a persistent refresh token without expiry")
	}
	loginClaims, err := tokens.Parse(login.Token)
	if err != nil || loginClaims.Subject != user.ID.String() || loginClaims.SessionID == "" {
		t.Fatalf("login access-token claims = %#v, error = %v", loginClaims, err)
	}
	loginSessionID, err := uuid.Parse(loginClaims.SessionID)
	if err != nil {
		t.Fatalf("parse login session ID: %v", err)
	}
	if active, err := refreshTokens.IsActiveSession(ctx, loginSessionID, user.ID, time.Now().UTC()); err != nil || !active {
		t.Fatalf("login session active = %v, error = %v", active, err)
	}

	rotated, err := auth.Refresh(ctx, login.RefreshToken)
	if err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if rotated.RefreshExpiresAt != nil || rotated.RefreshToken == "" || rotated.RefreshToken == login.RefreshToken {
		t.Fatal("refresh did not rotate the persistent refresh token")
	}
	rotatedClaims, err := tokens.Parse(rotated.Token)
	if err != nil || rotatedClaims.Subject != user.ID.String() || rotatedClaims.SessionID == "" {
		t.Fatalf("rotated access-token claims = %#v, error = %v", rotatedClaims, err)
	}
	rotatedSessionID, err := uuid.Parse(rotatedClaims.SessionID)
	if err != nil {
		t.Fatalf("parse rotated session ID: %v", err)
	}
	if active, err := refreshTokens.IsActiveSession(ctx, loginSessionID, user.ID, time.Now().UTC()); err != nil || active {
		t.Fatalf("previous session active = %v, error = %v; want inactive", active, err)
	}
	if active, err := refreshTokens.IsActiveSession(ctx, rotatedSessionID, user.ID, time.Now().UTC()); err != nil || !active {
		t.Fatalf("rotated session active = %v, error = %v", active, err)
	}
	if _, err := auth.Refresh(ctx, login.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatalf("replayed refresh token error = %v, want ErrInvalidRefresh", err)
	}
	if err := auth.Logout(ctx, rotated.RefreshToken); err != nil {
		t.Fatalf("Logout() error = %v", err)
	}
	if _, err := auth.Refresh(ctx, rotated.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatalf("refresh after logout error = %v, want ErrInvalidRefresh", err)
	}
}

func TestSecondLoginKeepsPreviousDeviceSignedIn(t *testing.T) {
	ctx := context.Background()
	users := newMemoryUsers()
	refreshTokens := newMemoryRefreshTokens()
	tokens := utils.NewTokenManager("0123456789abcdef0123456789abcdef", "test-issuer", time.Minute)
	auth := NewAuthService(users, tokens, refreshTokens)
	user, err := auth.Register(ctx, "single_pilot", "", "unique-passphrase")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	first, err := auth.Login(ctx, "single_pilot", "unique-passphrase")
	if err != nil {
		t.Fatalf("first Login() error = %v", err)
	}
	firstClaims, err := tokens.Parse(first.Token)
	if err != nil {
		t.Fatalf("parse first access token: %v", err)
	}
	firstSessionID, err := uuid.Parse(firstClaims.SessionID)
	if err != nil {
		t.Fatalf("parse first session ID: %v", err)
	}

	second, err := auth.Login(ctx, "single_pilot", "unique-passphrase")
	if err != nil {
		t.Fatalf("second Login() error = %v", err)
	}
	secondClaims, err := tokens.Parse(second.Token)
	if err != nil {
		t.Fatalf("parse second access token: %v", err)
	}
	secondSessionID, err := uuid.Parse(secondClaims.SessionID)
	if err != nil {
		t.Fatalf("parse second session ID: %v", err)
	}
	if firstSessionID == secondSessionID {
		t.Fatal("second login reused the first device's session")
	}
	if active, err := refreshTokens.IsActiveSession(ctx, firstSessionID, user.ID, time.Now().UTC()); err != nil || !active {
		t.Fatalf("first session active after second login = %v, error = %v; want active", active, err)
	}
	if active, err := refreshTokens.IsActiveSession(ctx, secondSessionID, user.ID, time.Now().UTC()); err != nil || !active {
		t.Fatalf("second session active = %v, error = %v", active, err)
	}
	if _, err := auth.Refresh(ctx, first.RefreshToken); err != nil {
		t.Fatalf("refresh from previous device error = %v, want success", err)
	}
	if _, err := auth.Refresh(ctx, second.RefreshToken); err != nil {
		t.Fatalf("refresh from second device error = %v, want success", err)
	}
}

func TestLogoutOtherSessionsKeepsCurrentDeviceSignedIn(t *testing.T) {
	ctx := context.Background()
	users := newMemoryUsers()
	refreshTokens := newMemoryRefreshTokens()
	tokens := utils.NewTokenManager("0123456789abcdef0123456789abcdef", "test-issuer", time.Minute)
	auth := NewAuthService(users, tokens, refreshTokens)
	user, err := auth.Register(ctx, "multi_pilot", "", "unique-passphrase")
	if err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	first, err := auth.Login(ctx, "multi_pilot", "unique-passphrase")
	if err != nil {
		t.Fatalf("first Login() error = %v", err)
	}
	second, err := auth.Login(ctx, "multi_pilot", "unique-passphrase")
	if err != nil {
		t.Fatalf("second Login() error = %v", err)
	}
	third, err := auth.Login(ctx, "multi_pilot", "unique-passphrase")
	if err != nil {
		t.Fatalf("third Login() error = %v", err)
	}
	thirdClaims, err := tokens.Parse(third.Token)
	if err != nil {
		t.Fatalf("parse third access token: %v", err)
	}
	thirdSessionID, err := uuid.Parse(thirdClaims.SessionID)
	if err != nil {
		t.Fatalf("parse third session ID: %v", err)
	}

	revoked, err := auth.LogoutOtherSessions(ctx, user.ID, thirdSessionID)
	if err != nil {
		t.Fatalf("LogoutOtherSessions() error = %v", err)
	}
	if revoked != 2 {
		t.Fatalf("revoked sessions = %d, want 2", revoked)
	}
	again, err := auth.LogoutOtherSessions(ctx, user.ID, thirdSessionID)
	if err != nil {
		t.Fatalf("second LogoutOtherSessions() error = %v", err)
	}
	if again != 0 {
		t.Fatalf("revoked sessions after repeat = %d, want 0", again)
	}
	if active, err := refreshTokens.IsActiveSession(ctx, thirdSessionID, user.ID, time.Now().UTC()); err != nil || !active {
		t.Fatalf("current session active = %v, error = %v; want active", active, err)
	}
	if _, err := auth.Refresh(ctx, third.RefreshToken); err != nil {
		t.Fatalf("refresh from current device error = %v, want success", err)
	}
	for name, token := range map[string]string{"first": first.RefreshToken, "second": second.RefreshToken} {
		if _, err := auth.Refresh(ctx, token); !errors.Is(err, ErrInvalidRefresh) {
			t.Fatalf("%s device refresh error = %v, want ErrInvalidRefresh", name, err)
		}
	}
}

func TestAuthServiceRejectsExpiredRefreshToken(t *testing.T) {
	ctx := context.Background()
	users := newMemoryUsers()
	refreshTokens := newMemoryRefreshTokens()
	tokens := utils.NewTokenManager("0123456789abcdef0123456789abcdef", "test-issuer", time.Minute)
	auth := NewAuthService(users, tokens, refreshTokens)
	if _, err := auth.Register(ctx, "idle_pilot", "", "unique-passphrase"); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	login, err := auth.Login(ctx, "idle_pilot", "unique-passphrase")
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}

	storedToken := refreshTokens.byHash[hashRefreshToken(login.RefreshToken)]
	expiredAt := time.Now().UTC().Add(-time.Second)
	storedToken.ExpiresAt = &expiredAt
	if _, err := auth.Refresh(ctx, login.RefreshToken); !errors.Is(err, ErrInvalidRefresh) {
		t.Fatalf("Refresh() after expiry error = %v, want ErrInvalidRefresh", err)
	}
}
