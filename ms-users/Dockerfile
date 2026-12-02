FROM golang:1.24

WORKDIR /app

RUN apt-get update && apt-get install -y ca-certificates

COPY go.mod go.sum ./
RUN go mod download
 
COPY internal internal/
# authKey.json (Firebase credentials) is optional so the image also builds for
# local dev mode; the [n] glob keeps COPY from failing when it is missing.
COPY authKey.jso[n] cmd/prod/main.go ./

RUN CGO_ENABLED=0 GOOS=linux go build -o ./docker-gs-ping

CMD ["./docker-gs-ping"]
