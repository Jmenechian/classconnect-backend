package tests

import (
	"net/http"
	"testing"

	"ms-users/internal"

	"github.com/stretchr/testify/require"
)

// Each of these tests is a way to act as someone else that used to work.

func TestSignUpWithSomeoneElsesTokenIsForbidden(t *testing.T) {
	env := newTestEnv(t)
	victim := newUser("victim", "victim@example.com")
	victim.Token = "token-attacker" // valid token, but issued to another uid

	status, _ := env.do(t, http.MethodPost, "/auth/signup", victim, nil)
	require.Equal(t, http.StatusForbidden, status)
}

func TestSignInWithSomeoneElsesTokenIsForbidden(t *testing.T) {
	env := newTestEnv(t)
	victim := newUser("victim", "victim@example.com")
	env.signUp(t, victim, false)
	env.signUp(t, newUser("attacker", "attacker@example.com"), false)

	victim.Token = "token-attacker"
	status, _ := env.do(t, http.MethodPost, "/auth/signin", victim, nil)
	require.Equal(t, http.StatusForbidden, status)
}

func TestSignUpCannotTakeOverAnotherAccountsEmail(t *testing.T) {
	env := newTestEnv(t)
	victim := newUser("victim", "shared@example.com")
	original := env.signUp(t, victim, false)

	status, _ := env.do(t, http.MethodPost, "/auth/signup", newUser("attacker", "shared@example.com"), nil)
	require.Equal(t, http.StatusConflict, status)

	// The original account is untouched and still signs in.
	_, raw := env.do(t, http.MethodGet, "/users/"+original.Id, nil, nil)
	require.Equal(t, "victim", decodeData[internal.AppUser](t, raw).UID)
	status, _ = env.do(t, http.MethodPost, "/auth/signin", victim, nil)
	require.Equal(t, http.StatusOK, status)
}

func TestOnlyAdminsCanCreateMoreAdmins(t *testing.T) {
	env := newTestEnv(t)
	first := newUser("admin-1", "admin1@example.com")
	env.signUp(t, first, true) // the first admin bootstraps the system

	user := newUser("uid-1", "student@example.com")
	env.signUp(t, user, false)

	second := newUser("admin-2", "admin2@example.com")
	status, _ := env.do(t, http.MethodPost, "/auth/admin/signup", second, nil)
	require.Equal(t, http.StatusUnauthorized, status, "no token")

	status, _ = env.do(t, http.MethodPost, "/auth/admin/signup", second, as(user))
	require.Equal(t, http.StatusForbidden, status, "a regular user")

	status, _ = env.do(t, http.MethodPost, "/auth/admin/signup", second, as(first))
	require.Equal(t, http.StatusCreated, status, "an existing admin")
}

func TestUsersCanOnlyChangeTheirOwnAccount(t *testing.T) {
	env := newTestEnv(t)
	owner := newUser("owner", "owner@example.com")
	other := newUser("other", "other@example.com")
	admin := newUser("admin-1", "admin@example.com")
	account := env.signUp(t, owner, false)
	env.signUp(t, other, false)
	env.signUp(t, admin, true)

	update := internal.UserUpdate{UID: owner.UID, Name: strPtr("changed")}
	revoked := newUser("owner", "owner@example.com")
	revoked.Token = "revoked"
	env.tokens.invalid["revoked"] = true

	requests := []struct {
		method, path string
		body         any
	}{
		{http.MethodPut, "/users/" + account.Id, update},
		{http.MethodPut, "/notifications/" + account.Id + "/mute", nil},
		{http.MethodPut, "/notifications/" + account.Id + "/unmute", nil},
		{http.MethodDelete, "/users/" + account.Id, nil},
	}
	for _, r := range requests {
		t.Run(r.method+" "+r.path, func(t *testing.T) {
			status, _ := env.do(t, r.method, r.path, r.body, nil)
			require.Equal(t, http.StatusUnauthorized, status, "no token")

			status, _ = env.do(t, r.method, r.path, r.body, as(revoked))
			require.Equal(t, http.StatusUnauthorized, status, "revoked token")

			status, _ = env.do(t, r.method, r.path, r.body, map[string]string{"Token": "token-ghost"})
			require.Equal(t, http.StatusUnauthorized, status, "valid token, but no account")

			status, _ = env.do(t, r.method, r.path, r.body, as(other))
			require.Equal(t, http.StatusForbidden, status, "another user")
		})
	}

	// Admins can manage any account (delete last, since it removes it).
	for _, r := range requests {
		status, raw := env.do(t, r.method, r.path, r.body, as(admin))
		require.Less(t, status, 300, "admin %s %s: %s", r.method, r.path, raw)
	}
}

func TestBearerHeaderIsAccepted(t *testing.T) {
	env := newTestEnv(t)
	u := newUser("uid-1", "student@example.com")
	created := env.signUp(t, u, false)

	status, _ := env.do(t, http.MethodPut, "/notifications/"+created.Id+"/mute", nil,
		map[string]string{"Authorization": "Bearer " + u.Token})
	require.Equal(t, http.StatusOK, status)
}

func TestSendingNotificationsNeedsAdminOrServiceKey(t *testing.T) {
	env := newTestEnv(t)
	user := newUser("uid-1", "student@example.com")
	admin := newUser("admin-1", "admin@example.com")
	target := env.signUp(t, user, false)
	env.signUp(t, admin, true)
	notif := internal.Notification{Title: "Spam", Message: "hi", Users: []string{target.Id}}

	status, _ := env.do(t, http.MethodPost, "/notifications", notif, nil)
	require.Equal(t, http.StatusUnauthorized, status, "anonymous")

	status, _ = env.do(t, http.MethodPost, "/notifications", notif, map[string]string{"X-Service-Key": "wrong"})
	require.Equal(t, http.StatusUnauthorized, status, "wrong service key")

	status, _ = env.do(t, http.MethodPost, "/notifications", notif, as(user))
	require.Equal(t, http.StatusForbidden, status, "regular user")
	require.Empty(t, env.tokens.sent, "nothing was sent")

	status, _ = env.do(t, http.MethodPost, "/notifications", notif, as(admin))
	require.Equal(t, http.StatusCreated, status, "admin")

	status, _ = env.do(t, http.MethodPost, "/notifications", notif, map[string]string{"X-Service-Key": testServiceKey})
	require.Equal(t, http.StatusCreated, status, "service key")
}

func TestVerifyWorksFromEverySignedInDevice(t *testing.T) {
	env := newTestEnv(t)
	u := newUser("uid-1", "student@example.com")
	created := env.signUp(t, u, false)

	// Signing in on a second device stores a new token. The first device's
	// token is still valid in Firebase and must keep working.
	env.tokens.uids["phone-token"] = u.UID
	phone := u
	phone.Token = "phone-token"
	status, _ := env.do(t, http.MethodPost, "/auth/signin", phone, nil)
	require.Equal(t, http.StatusOK, status)

	for _, token := range []string{u.Token, "phone-token"} {
		status, raw := env.do(t, http.MethodGet, "/auth/verify", nil, map[string]string{"Token": token})
		require.Equal(t, http.StatusOK, status, token)
		require.Equal(t, created.Id, decodeData[internal.UserVerification](t, raw).Id)
	}
}
