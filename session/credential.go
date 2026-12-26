package session

import (
	"context"
	"net/http"
	"net/url"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/accounts"
	"github.com/cloudflare/cloudflare-go/v7/user"
)

// TokenStatus is whether Cloudflare takes a token.
type TokenStatus string

const (
	TokenActive   TokenStatus = "active"
	TokenDisabled TokenStatus = "disabled"
	TokenExpired  TokenStatus = "expired"
)

// Credential is what a session signs its requests with, as Cloudflare knows it. It holds no secret.
type Credential struct {
	// GlobalKey says that it is a user's global API key, which can do whatever the user can and does not expire; it has none of a token's fields.
	GlobalKey bool
	// ID names the token, and AccountID the account that owns it, empty for a user's.
	ID, AccountID string
	Status        TokenStatus
	// NotBefore and Expires bound when the token works, each zero for no bound.
	NotBefore, Expires time.Time
	// Name is what the token is called, and Email whose it is. Each is empty where the credentials may not read it, which takes "API Tokens: Read" and "User Details: Read".
	Name, Email string
}

// State is the token's status at now: Cloudflare may still call a token active whose time has passed.
func (c Credential) State(now time.Time) TokenStatus {
	if c.Status == TokenActive && !c.Expires.IsZero() && !now.Before(c.Expires) {
		return TokenExpired
	}
	return c.Status
}

// Credential asks Cloudflare what the session signs its requests with. A token of an account is known to that account alone, so accountID is one the session reaches.
func (s *Session) Credential(ctx context.Context, accountID string) (Credential, error) {
	if s.globalKey {
		email, err := s.email(ctx)
		if err != nil {
			return Credential{}, err
		}
		return Credential{GlobalKey: true, Email: email}, nil
	}
	mine, err := user.NewTokenService(s.options...).Verify(ctx)
	if err == nil {
		c := Credential{ID: mine.ID, Status: TokenStatus(mine.Status), NotBefore: mine.NotBefore, Expires: mine.ExpiresOn}
		if c.Name, err = s.tokenName(ctx, "user/tokens/", c.ID); err != nil && !refused(err) {
			return Credential{}, err
		}
		if c.Email, err = s.email(ctx); err != nil && !refused(err) {
			return Credential{}, err
		}
		return c, nil
	}
	if !refused(err) || accountID == "" {
		return Credential{}, err
	}
	theirs, otherErr := accounts.NewTokenService(s.options...).Verify(ctx, accounts.TokenVerifyParams{AccountID: cloudflare.F(accountID)})
	if otherErr != nil {
		if refused(otherErr) {
			// Neither knows it: what the user's side says is about the token, not about the account.
			return Credential{}, err
		}
		return Credential{}, otherErr
	}
	c := Credential{ID: theirs.ID, AccountID: accountID, Status: TokenStatus(theirs.Status), NotBefore: theirs.NotBefore, Expires: theirs.ExpiresOn}
	if c.Name, err = s.tokenName(ctx, "accounts/"+url.PathEscape(accountID)+"/tokens/", c.ID); err != nil && !refused(err) {
		return Credential{}, err
	}
	return c, nil
}

// tokenName is what the token id under path is called.
func (s *Session) tokenName(ctx context.Context, path, id string) (string, error) {
	var token struct {
		Name string `json:"name"`
	}
	err := s.JSON(ctx, http.MethodGet, path+url.PathEscape(id), nil, nil, &token)
	return token.Name, err
}

// email is the user's address.
func (s *Session) email(ctx context.Context) (string, error) {
	var me struct {
		Email string `json:"email"`
	}
	err := s.JSON(ctx, http.MethodGet, "user", nil, nil, &me)
	return me.Email, err
}

// refused reports whether err is Cloudflare's no, rather than a request that got no proper answer.
func refused(err error) bool {
	e, ok := AsAPIError(err)
	return ok && e.Status < http.StatusInternalServerError && e.Status != http.StatusTooManyRequests
}
