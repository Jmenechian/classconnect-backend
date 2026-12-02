package tests

import (
	"log"
	"ms-users/internal"
)

// NewMockRepository connects to a real MongoDB but swaps Firebase and Brevo
// for in-memory fakes, so the service can run without external credentials.
func NewMockRepository(dbUri string, dbName string, collectionName string) internal.UserRepository {
	client, err := internal.InitializeDB(dbUri)
	if err != nil {
		log.Fatal(err)
	}
	collection := client.Database(dbName).Collection(collectionName)

	return internal.NewUserService(client, collection, &mockTokenService{}, internal.NewMockEmailService())
}
