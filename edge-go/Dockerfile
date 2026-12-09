FROM golang:1.24-alpine AS builder
WORKDIR /app
RUN apk add --no-cache gcc musl-dev
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=1 go build -o /kiosk ./cmd/kiosk

FROM alpine:latest
WORKDIR /app
# poppler-utils: pdfinfo for page counting (W2-4)
RUN apk add --no-cache poppler-utils
COPY --from=builder /kiosk /kiosk
# Ledger loads its schema from the embedded FS; keep the source tree out.
EXPOSE 8081
ENTRYPOINT ["/kiosk"]
