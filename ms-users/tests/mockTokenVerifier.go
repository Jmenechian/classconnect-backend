package tests

// mockTokenService stands in for Firebase in tests. Every token is accepted
// except the ones listed in invalid, and push notifications are recorded
// instead of being sent.
type mockTokenService struct {
	invalid map[string]bool
	sent    [][]string
}

func (m *mockTokenService) VerifyToken(token string) (bool, error) {
	return !m.invalid[token], nil
}

func (m *mockTokenService) SendNotification(title string, message string, metadata map[string]string, tokens []string) error {
	m.sent = append(m.sent, tokens)
	return nil
}
