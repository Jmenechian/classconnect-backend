package internal

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/gorilla/mux"
)

// Dev mode lets the whole stack run locally without Firebase or Brevo
// credentials. It is enabled with AUTH_MODE=dev and refused in production.
//
//   - A token "dev-<uid>" is accepted as a valid token for <uid>.
//   - Push notifications are recorded instead of being sent, and can be read
//     at GET /dev/outbox. That is how the end-to-end test checks that a
//     notification published by ms-courses reached ms-users.

// SentNotification is one push notification recorded by the dev sender.
type SentNotification struct {
	Title    string            `json:"title"`
	Message  string            `json:"message"`
	Metadata map[string]string `json:"metadata"`
	Tokens   []string          `json:"tokens"`
}

type devTokenService struct {
	mu     sync.Mutex
	outbox []SentNotification
}

func (d *devTokenService) VerifyToken(token string) (string, error) {
	uid, ok := strings.CutPrefix(token, "dev-")
	if !ok || uid == "" {
		return "", errors.New("dev mode only accepts tokens of the form dev-<uid>")
	}
	return uid, nil
}

func (d *devTokenService) SendNotification(title string, message string, metadata map[string]string, tokens []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.outbox = append(d.outbox, SentNotification{Title: title, Message: message, Metadata: metadata, Tokens: tokens})
	log.Printf("Dev mode: recorded notification %q for %d device(s)", title, len(tokens))
	return nil
}

func (d *devTokenService) sent() []SentNotification {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]SentNotification(nil), d.outbox...)
}

// InitializeDev builds the app with real MongoDB but fake Firebase and Brevo.
func InitializeDev(dbUri string, dbName string, collectionName string) *App {
	client, err := InitializeDB(dbUri)
	if err != nil {
		log.Fatal(err)
	}
	dev := &devTokenService{}

	a := &App{
		Repository: NewUserService(client, client.Database(dbName).Collection(collectionName), dev, NewMockEmailService()),
		Router:     mux.NewRouter(),
		ServiceKey: os.Getenv("SERVICE_API_KEY"),
	}
	a.Router.HandleFunc("/dev/outbox", func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewEncoder(w).Encode(map[string]any{"data": dev.sent()}); err != nil {
			log.Println("Error encoding response:", err)
		}
	}).Methods("GET")
	a.InitializeRoutes()
	return a
}
