# Build stage
FROM golang:1.25-alpine AS builder

RUN apk add --no-cache gcc musl-dev

WORKDIR /src

# Cache module downloads.
COPY go.mod go.sum ./
RUN go mod download

# Copy source and build a static binary.
COPY . .
RUN CGO_ENABLED=1 GOOS=linux go build -ldflags='-s -w -extldflags "-static"' -o /maia ./cmd/maia/

# Runtime stage
FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata nodejs docker-cli

COPY --from=builder /maia /usr/local/bin/maia

# Default config path (can be overridden via --config flag).
ENV MAIA_CONFIG=/etc/maia/config.yaml

EXPOSE 8002

ENTRYPOINT ["maia"]
CMD ["--config", "/etc/maia/config.yaml"]
