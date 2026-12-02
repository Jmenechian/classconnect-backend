# ClassConnect

[![CI](https://github.com/Jmenechian/classconnect-backend/actions/workflows/ci.yml/badge.svg)](https://github.com/Jmenechian/classconnect-backend/actions/workflows/ci.yml)

Backend for ClassConnect, a mobile app where teachers create courses and exams and students enroll, submit work and get feedback.

We built it as a team project at FIUBA (Universidad de Buenos Aires).

## How it's organized

It has two services, each with its own database:

| Service | Stack | What it handles |
| :--- | :--- | :--- |
| `ms-courses` | Python, FastAPI, SQLAlchemy, PostgreSQL | Courses, modules, enrollments, exams, submissions, feedback and stats |
| `ms-users` | Go, Gin, MongoDB | Users, profiles, roles, and sending notifications |

```mermaid
flowchart LR
    App[Mobile app] --> C[ms-courses]
    App --> U[ms-users]
    C --> PG[(PostgreSQL)]
    U --> MG[(MongoDB)]
    C --> GM[Gemini API]
    C --> MQ[[RabbitMQ]]
    MQ --> U
    U --> FCM[Firebase push]
    U --> BR[Brevo email]
```

Both services check the user's Firebase token. In `ms-users` the token decides who you are: sign-up and sign-in only work for the UID the token was issued to, and changing or deleting an account needs that account's own token or an admin's (see [Authorization](#authorization)). When something happens in a course (a new exam, a grade, and so on), `ms-courses` publishes a message to RabbitMQ. `ms-users` picks it up and sends the push notification or email, so neither service has to wait on the other.

Open-ended exam answers are sent to Gemini with a grading prompt. We parse the reply into a score and a comment for the student and save both. The tests mock the model so they don't depend on the API.

Both services send traces to Datadog APM and were deployed to Heroku.

## What I worked on

In `ms-courses` I built the Gemini grading, the courses, modules and enrollments endpoints, and the stats endpoints. I also added the Datadog instrumentation, reworked part of the Heroku deploy and wrote part of the tests. I made some changes to `ms-users` as well, but I didn't build that service or the notifications.

## Running it

The whole backend starts with one command, with no cloud accounts or keys:

```bash
docker compose up --build
```

This starts both services, PostgreSQL, MongoDB and RabbitMQ. `ms-users` runs in a dev mode (`AUTH_MODE=dev`) that stands in for Firebase:

- A token of the form `dev-<uid>` counts as a valid Firebase token for `<uid>`.
- Push notifications are recorded at `GET /dev/outbox` instead of being sent.

Dev mode refuses to start when `ENVIRONMENT=production`.

| What | Where |
| :--- | :--- |
| ms-courses API docs | http://localhost:8000/docs |
| ms-users | http://localhost:8001 |
| Notifications sent | http://localhost:8001/dev/outbox |
| RabbitMQ console | http://localhost:15672 (guest / guest) |

Set `GEMINI_API_KEY` before starting if you want AI grading to work.

Each service also has its own Docker Compose file for working on it alone:

```bash
cd ms-courses
cp .env.example .env    # fill in the database settings and GEMINI_API_KEY
docker compose up --build
```

```bash
cd ms-users
cp .env.example .env
docker compose --env-file .env up --build
```

## Authorization

`ms-users` reads the Firebase ID token from the `Token` header (or `Authorization: Bearer <token>`), verifies it, and acts as the user that token was issued to.

| Endpoint | Who can call it |
| :--- | :--- |
| `POST /auth/signup`, `POST /auth/signin` | Anyone, but only for the UID inside their own token |
| `POST /auth/admin/signup` | Anyone for the first admin, then only admins |
| `PUT /users/{id}`, `DELETE /users/{id}`, `PUT /notifications/{id}/mute`, `PUT /notifications/{id}/unmute` | That user, or an admin |
| `POST /notifications` | Admins, or another service sending `X-Service-Key` |
| `GET` endpoints | Open, since `ms-courses` reads user profiles server to server |

An email can belong to only one account, so a sign-up with an email already registered to a different UID gets `409 Conflict`.

## Tests

Both test suites run against real databases, not mocks. External services (Firebase, Brevo, Gemini, the other microservice) are faked.

| Service | Tests | Database |
| :--- | :--- | :--- |
| `ms-courses` | pytest through FastAPI's `TestClient`, covering courses, enrollments, exams, AI grading and stats | PostgreSQL |
| `ms-users` | Go tests that drive the real HTTP router with `httptest`, one fresh database per test | MongoDB |

[`ci.yml`](.github/workflows/ci.yml) runs lint and both suites in GitHub Actions on every push and pull request, with PostgreSQL and MongoDB as service containers.

After that, CI starts the full stack and runs the end-to-end tests in [`e2e/`](e2e/test_stack.py). These follow a real request across both services:

1. A teacher creates a course in `ms-courses`.
2. `ms-courses` publishes a notification to RabbitMQ.
3. `ms-users` consumes it, looks up the teacher's device in MongoDB and sends the push.

The tests also check that enrolling a student asks `ms-users` whether the student exists, that `ms-courses` checks permissions through `ms-users`, and that muted users get nothing. To run them locally:

```bash
docker compose up -d --build --wait
pip install -r e2e/requirements.txt
pytest e2e
```

To run them locally, each folder has a `docker-compose.test.yml`:

```bash
docker compose -f docker-compose.test.yml up --build --abort-on-container-exit --exit-code-from test
```

Or run `ms-users` directly against any MongoDB:

```bash
cd ms-users
MONGO_URI="mongodb://localhost:27017" go test ./...
```

Without `MONGO_URI` the Go tests try `localhost:27017` and skip if nothing answers.
