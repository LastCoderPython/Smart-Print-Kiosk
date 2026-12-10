FROM golang:1.27-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -o /cloud-server ./cmd/server

FROM alpine:latest
WORKDIR /
COPY --from=builder /cloud-server /cloud-server
# Need to copy schema for local SQLite/fallback (though Postgres uses it too)
COPY internal/db/schema.sql /internal/db/schema.sql
EXPOSE 8000
CMD ["/cloud-server"]
