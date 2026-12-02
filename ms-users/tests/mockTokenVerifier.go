package tests

import (
	"errors"
	"strings"
)

// mockTokenService stands in for Firebase in tests. A token "token-<uid>" is
// valid for <uid>; extra tokens can be mapped in uids, and any token in
// invalid is rejected. Push notifications are recorded instead of sent.
type mockTokenService struct {
	uids    map[string]string
	invalid map[string]bool
	sent    [][]string
}

func (m *mockTokenService) VerifyToken(token string) (string, error) {
	if m.invalid[token] {
		return "", errors.New("token revoked")
	}
	if uid, ok := m.uids[token]; ok {
		return uid, nil
	}
	if uid, ok := strings.CutPrefix(token, "token-"); ok && uid != "" {
		return uid, nil
	}
	return "", errors.New("token not recognized")
}

func (m *mockTokenService) SendNotification(title string, message string, metadata map[string]string, tokens []string) error {
	m.sent = append(m.sent, tokens)
	return nil
}
