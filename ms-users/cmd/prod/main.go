package main

import (
	"fmt"
	"log"
	"ms-users/internal"
	"os"

	"gopkg.in/DataDog/dd-trace-go.v1/ddtrace/tracer"
)

func main() {
	// Start the tracer
	tracer.Start(
		tracer.WithService("ms-users"),
		tracer.WithEnv(os.Getenv("ENVIRONMENT")),
	)
	defer tracer.Stop()

	var uri string
	env := os.Getenv("ENVIRONMENT")
	if env == "production" {
		uri = os.Getenv("MONGO_URI")
	} else {
		uri = fmt.Sprintf("mongodb://%s:%s@%s:%s/%s?authSource=admin",
			os.Getenv("MONGO_USER"),
			os.Getenv("MONGO_PASSWORD"),
			os.Getenv("DATABASE_HOST"),
			os.Getenv("DATABASE_PORT"),
			os.Getenv("MONGO_DB"),
		)	
	}

	var app *internal.App
	if os.Getenv("AUTH_MODE") == "dev" {
		if env == "production" {
			log.Fatal("AUTH_MODE=dev accepts fake tokens and must never run in production")
		}
		log.Println("Running in dev mode: fake Firebase tokens (dev-<uid>), notifications recorded at /dev/outbox")
		app = internal.InitializeDev(uri, os.Getenv("MONGO_DB"), os.Getenv("MONGO_COLLECTION"))
	} else {
		app = internal.Initialize(uri, os.Getenv("MONGO_DB"), os.Getenv("MONGO_COLLECTION"))
	}

	// Consume notifications from ms-courses whenever a broker is configured.
	if env == "production" || os.Getenv("CLOUDAMQP_URL") != "" {
		go internal.ConsumeNotifications(app)
	}

	app.Run(os.Getenv("HOST"), os.Getenv("PORT"))
}
