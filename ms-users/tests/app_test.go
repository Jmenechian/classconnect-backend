package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"ms-users/internal"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// These tests run the real HTTP handlers and the real MongoDB queries.
// Firebase and Brevo are replaced by fakes.
//
// MongoDB is read from MONGO_URI (default mongodb://localhost:27017). When
// MONGO_URI is not set and no local MongoDB answers, the tests are skipped.
// When it is set (as in CI), a missing database fails the run.

const testServiceKey = "test-service-key"

// as returns the headers that authenticate a request as u.
func as(u internal.User) map[string]string { return map[string]string{"Token": u.Token} }

type testEnv struct {
	server *httptest.Server
	tokens *mockTokenService
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()

	uri, explicit := os.LookupEnv("MONGO_URI")
	if !explicit {
		uri = "mongodb://localhost:27017"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	client, err := mongo.Connect(ctx, options.Client().ApplyURI(uri).SetServerSelectionTimeout(3*time.Second))
	if err == nil {
		err = client.Ping(ctx, nil)
	}
	if err != nil {
		if explicit {
			t.Fatalf("cannot reach MongoDB at MONGO_URI: %v", err)
		}
		t.Skipf("skipping: no MongoDB at %s (set MONGO_URI to run these tests): %v", uri, err)
	}

	// Each test gets its own database so tests don't depend on each other.
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	db := client.Database("ms_users_test_" + hex.EncodeToString(suffix))
	t.Cleanup(func() {
		_ = db.Drop(context.Background())
		_ = client.Disconnect(context.Background())
	})

	tokens := &mockTokenService{uids: map[string]string{}, invalid: map[string]bool{}}
	app := &internal.App{
		Repository: internal.NewUserService(client, db.Collection("users"), tokens, internal.NewMockEmailService()),
		Router:     mux.NewRouter(),
		ServiceKey: testServiceKey,
	}
	app.InitializeRoutes()

	server := httptest.NewServer(app.Router)
	t.Cleanup(server.Close)

	return &testEnv{server: server, tokens: tokens}
}

func (e *testEnv) do(t *testing.T, method, path string, body any, headers map[string]string) (int, []byte) {
	t.Helper()

	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(payload)
	}

	req, err := http.NewRequest(method, e.server.URL+path, reader)
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, raw
}

func decodeData[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var res struct {
		Data T `json:"data"`
	}
	require.NoError(t, json.Unmarshal(raw, &res), string(raw))
	return res.Data
}

func strPtr(s string) *string { return &s }

func newUser(uid, email string) internal.User {
	return internal.User{UID: uid, Token: "token-" + uid, NotifToken: "notif-" + uid, Email: email}
}

func (e *testEnv) signUp(t *testing.T, u internal.User, admin bool) internal.User {
	t.Helper()
	path := "/auth/signup"
	if admin {
		path = "/auth/admin/signup"
	}
	status, raw := e.do(t, http.MethodPost, path, u, nil)
	require.Equal(t, http.StatusCreated, status, string(raw))
	return decodeData[internal.User](t, raw)
}

func TestSignUpUser(t *testing.T) {
	env := newTestEnv(t)
	u := newUser("uid-1", "student@example.com")

	created := env.signUp(t, u, false)
	require.NotEmpty(t, created.Id)
	require.Equal(t, u.UID, created.UID)
	require.Equal(t, u.Email, created.Email)
	require.False(t, created.IsAdmin)

	status, raw := env.do(t, http.MethodGet, "/users", nil, nil)
	require.Equal(t, http.StatusOK, status)
	users := decodeData[[]internal.AppUser](t, raw)
	require.Len(t, users, 1)
	require.Equal(t, created.Id, users[0].Id)
}

func TestSignUpIsIdempotentForTheSameUser(t *testing.T) {
	env := newTestEnv(t)
	u := newUser("uid-1", "student@example.com")

	first := env.signUp(t, u, false)
	u.NotifToken = "new-device"
	second := env.signUp(t, u, false)

	require.Equal(t, first.Id, second.Id)
	require.Equal(t, "new-device", second.NotifToken)
}

func TestSignUpKeepsProfileFields(t *testing.T) {
	env := newTestEnv(t)
	u := newUser("uid-1", "student@example.com")
	u.Name, u.Surname, u.Country = strPtr("Ada"), strPtr("Lovelace"), strPtr("Argentina")

	created := env.signUp(t, u, false)

	status, raw := env.do(t, http.MethodGet, "/users/"+created.Id, nil, nil)
	require.Equal(t, http.StatusOK, status)
	got := decodeData[internal.AppUser](t, raw)
	require.Equal(t, "Ada", *got.Name)
	require.Equal(t, "Lovelace", *got.Surname)
	require.NotNil(t, got.Country, "country set at sign up should be returned")
	require.Equal(t, "Argentina", *got.Country)

	// Updating the profile later must change the same field, not add a second one.
	status, _ = env.do(t, http.MethodPut, "/users/"+created.Id, internal.UserUpdate{UID: u.UID, Country: strPtr("Chile")}, as(u))
	require.Equal(t, http.StatusOK, status)
	_, raw = env.do(t, http.MethodGet, "/users/"+created.Id, nil, nil)
	require.Equal(t, "Chile", *decodeData[internal.AppUser](t, raw).Country)
}

func TestSignUpValidation(t *testing.T) {
	env := newTestEnv(t)

	cases := map[string]internal.User{
		"missing uid":         {Token: "t", NotifToken: "n", Email: "a@b.c"},
		"missing token":       {UID: "u", NotifToken: "n", Email: "a@b.c"},
		"missing email":       {UID: "u", Token: "t", NotifToken: "n"},
		"missing notif token": {UID: "u", Token: "t", Email: "a@b.c"},
	}
	for name, u := range cases {
		t.Run(name, func(t *testing.T) {
			status, _ := env.do(t, http.MethodPost, "/auth/signup", u, nil)
			require.Equal(t, http.StatusBadRequest, status)
		})
	}
}

func TestSignUpRejectsInvalidToken(t *testing.T) {
	env := newTestEnv(t)
	u := newUser("uid-1", "student@example.com")
	env.tokens.invalid[u.Token] = true

	status, _ := env.do(t, http.MethodPost, "/auth/signup", u, nil)
	require.Equal(t, http.StatusUnauthorized, status)
}

func TestAdminSignUp(t *testing.T) {
	env := newTestEnv(t)
	env.signUp(t, newUser("uid-1", "student@example.com"), false)
	admin := env.signUp(t, newUser("admin-1", "admin@example.com"), true)
	require.True(t, admin.IsAdmin)

	status, raw := env.do(t, http.MethodGet, "/admins", nil, nil)
	require.Equal(t, http.StatusOK, status)
	admins := decodeData[[]internal.AppUser](t, raw)
	require.Len(t, admins, 1)
	require.Equal(t, admin.Id, admins[0].Id)

	status, _ = env.do(t, http.MethodGet, "/admins/"+admin.Id, nil, nil)
	require.Equal(t, http.StatusOK, status)
}

func TestSignIn(t *testing.T) {
	env := newTestEnv(t)
	user := newUser("uid-1", "student@example.com")
	admin := newUser("admin-1", "admin@example.com")
	env.signUp(t, user, false)
	env.signUp(t, admin, true)

	cases := []struct {
		name     string
		path     string
		who      internal.User
		expected int
	}{
		{"user as user", "/auth/signin", user, http.StatusOK},
		{"admin as admin", "/auth/admin/signin", admin, http.StatusOK},
		{"admin as user", "/auth/signin", admin, http.StatusNotFound},
		{"user as admin", "/auth/admin/signin", user, http.StatusNotFound},
		{"unknown user", "/auth/signin", newUser("nobody", "nobody@example.com"), http.StatusNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, raw := env.do(t, http.MethodPost, c.path, c.who, nil)
			require.Equal(t, c.expected, status, string(raw))
		})
	}
}

func TestSignInUpdatesTokens(t *testing.T) {
	env := newTestEnv(t)
	u := newUser("uid-1", "student@example.com")
	created := env.signUp(t, u, false)

	u.Token = "fresh-token"
	env.tokens.uids["fresh-token"] = u.UID
	status, _ := env.do(t, http.MethodPost, "/auth/signin", u, nil)
	require.Equal(t, http.StatusOK, status)

	status, raw := env.do(t, http.MethodGet, "/auth/verify", nil, map[string]string{"Token": "fresh-token"})
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, created.Id, decodeData[internal.UserVerification](t, raw).Id)
}

func TestVerify(t *testing.T) {
	env := newTestEnv(t)
	u := newUser("uid-1", "student@example.com")
	created := env.signUp(t, u, false)

	status, raw := env.do(t, http.MethodGet, "/auth/verify", nil, map[string]string{"Token": u.Token})
	require.Equal(t, http.StatusOK, status)
	v := decodeData[internal.UserVerification](t, raw)
	require.Equal(t, created.Id, v.Id)
	require.False(t, v.IsAdmin)

	status, _ = env.do(t, http.MethodGet, "/auth/verify", nil, nil)
	require.Equal(t, http.StatusUnauthorized, status, "missing token")

	status, _ = env.do(t, http.MethodGet, "/auth/verify", nil, map[string]string{"Token": "unknown"})
	require.Equal(t, http.StatusUnauthorized, status, "token that belongs to nobody")

	env.tokens.invalid[u.Token] = true
	status, _ = env.do(t, http.MethodGet, "/auth/verify", nil, map[string]string{"Token": u.Token})
	require.Equal(t, http.StatusUnauthorized, status, "token rejected by Firebase")
}

func TestGetUserNotFound(t *testing.T) {
	env := newTestEnv(t)

	status, _ := env.do(t, http.MethodGet, "/users/not-an-object-id", nil, nil)
	require.Equal(t, http.StatusNotFound, status)

	status, _ = env.do(t, http.MethodGet, "/users/000000000000000000000000", nil, nil)
	require.Equal(t, http.StatusNotFound, status)
}

func TestUpdateUser(t *testing.T) {
	env := newTestEnv(t)
	u := newUser("uid-1", "student@example.com")
	created := env.signUp(t, u, false)

	update := internal.UserUpdate{UID: u.UID, Name: strPtr("Grace"), Country: strPtr("Uruguay")}
	status, _ := env.do(t, http.MethodPut, "/users/"+created.Id, update, as(u))
	require.Equal(t, http.StatusOK, status)

	status, raw := env.do(t, http.MethodGet, "/users/"+created.Id, nil, nil)
	require.Equal(t, http.StatusOK, status)
	got := decodeData[internal.AppUser](t, raw)
	require.Equal(t, "Grace", *got.Name)
	require.Equal(t, "Uruguay", *got.Country)
	require.Nil(t, got.Surname, "fields not sent stay untouched")

	status, _ = env.do(t, http.MethodPut, "/users/"+created.Id, internal.UserUpdate{}, as(u))
	require.Equal(t, http.StatusBadRequest, status, "uid is required")

	admin := newUser("admin-1", "admin@example.com")
	env.signUp(t, admin, true)
	status, _ = env.do(t, http.MethodPut, "/users/000000000000000000000000", update, as(admin))
	require.Equal(t, http.StatusNotFound, status)
}

func TestDeleteUser(t *testing.T) {
	env := newTestEnv(t)
	u := newUser("uid-1", "student@example.com")
	created := env.signUp(t, u, false)
	admin := newUser("admin-1", "admin@example.com")
	env.signUp(t, admin, true)

	status, _ := env.do(t, http.MethodDelete, "/users/"+created.Id, nil, as(u))
	require.Equal(t, http.StatusNoContent, status)

	status, _ = env.do(t, http.MethodGet, "/users/"+created.Id, nil, nil)
	require.Equal(t, http.StatusNotFound, status)

	status, _ = env.do(t, http.MethodDelete, "/users/"+created.Id, nil, as(admin))
	require.Equal(t, http.StatusNotFound, status, "deleting twice")
}

func TestMuteAndUnmute(t *testing.T) {
	env := newTestEnv(t)
	u := newUser("uid-1", "student@example.com")
	created := env.signUp(t, u, false)

	status, _ := env.do(t, http.MethodPut, "/notifications/"+created.Id+"/mute", nil, as(u))
	require.Equal(t, http.StatusOK, status)
	_, raw := env.do(t, http.MethodGet, "/users/"+created.Id, nil, nil)
	require.True(t, decodeData[internal.AppUser](t, raw).MuteNotif)

	status, _ = env.do(t, http.MethodPut, "/notifications/"+created.Id+"/unmute", nil, as(u))
	require.Equal(t, http.StatusOK, status)
	_, raw = env.do(t, http.MethodGet, "/users/"+created.Id, nil, nil)
	require.False(t, decodeData[internal.AppUser](t, raw).MuteNotif)

	admin := newUser("admin-1", "admin@example.com")
	env.signUp(t, admin, true)
	status, _ = env.do(t, http.MethodPut, "/notifications/000000000000000000000000/mute", nil, as(admin))
	require.Equal(t, http.StatusNotFound, status)
}

func TestPushNotificationSkipsMutedUsers(t *testing.T) {
	env := newTestEnv(t)
	a := env.signUp(t, newUser("uid-a", "a@example.com"), false)
	userB := newUser("uid-b", "b@example.com")
	b := env.signUp(t, userB, false)

	status, _ := env.do(t, http.MethodPut, "/notifications/"+b.Id+"/mute", nil, as(userB))
	require.Equal(t, http.StatusOK, status)

	notif := internal.Notification{Title: "New exam", Message: "Algebra I", Users: []string{a.Id, b.Id}}
	status, raw := env.do(t, http.MethodPost, "/notifications", notif, map[string]string{"X-Service-Key": testServiceKey})
	require.Equal(t, http.StatusCreated, status, string(raw))

	require.Len(t, env.tokens.sent, 1)
	require.Equal(t, []string{"notif-uid-a"}, env.tokens.sent[0])
}

func TestSearchUsersByEmail(t *testing.T) {
	env := newTestEnv(t)
	env.signUp(t, newUser("uid-1", "ana.perez@example.com"), false)
	env.signUp(t, newUser("uid-2", "anaXperez@example.com"), false)
	env.signUp(t, newUser("uid-3", "bruno@example.com"), false)
	env.signUp(t, newUser("admin-1", "ana.admin@example.com"), true)

	search := func(prefix string) []internal.AppUser {
		t.Helper()
		status, raw := env.do(t, http.MethodGet, "/users/search?prefix="+prefix, nil, nil)
		require.Equal(t, http.StatusOK, status, string(raw))
		return decodeData[[]internal.AppUser](t, raw)
	}

	require.Len(t, search("ana"), 2, "admins are left out")
	require.Len(t, search("ANA"), 2, "case insensitive")
	require.Len(t, search("ana.perez"), 1, "the dot is matched literally, not as a regex wildcard")
	require.Empty(t, search("%28"), "a regex metacharacter in the prefix does not break the query")

	status, _ := env.do(t, http.MethodGet, "/users/search", nil, nil)
	require.Equal(t, http.StatusBadRequest, status)
}

func TestCORSPreflight(t *testing.T) {
	env := newTestEnv(t)

	status, _ := env.do(t, http.MethodOptions, "/users", nil, nil)
	require.Equal(t, http.StatusOK, status)
}
