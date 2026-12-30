FROM golang:1.27 AS builder

ARG COMPONENT
ARG VERSION=dev
ARG COMMIT
ARG BUILD_DATE

WORKDIR /app
COPY go.mod go.sum ./
COPY proto/go.mod proto/go.sum ./proto/

RUN go mod download

COPY . .
RUN case "$COMPONENT" in \
      api|dispatcher|scheduler) ;; \
      *) echo "COMPONENT must be api, dispatcher or scheduler" >&2; exit 1 ;; \
    esac
RUN GOWORK=off \
    CGO_ENABLED=0 \
    GOOS=linux \
    go build -ldflags "-s -w \
    -X github.com/runcoil/runcoil/internal/build.Version=${VERSION} \
    -X github.com/runcoil/runcoil/internal/build.Commit=${COMMIT} \
    -X github.com/runcoil/runcoil/internal/build.BuildDate=${BUILD_DATE}" \
    -o main ./cmd/runcoil-${COMPONENT}


FROM alpine:3.25 AS prod

WORKDIR /app

RUN addgroup -S appuser && adduser -S appuser -G appuser

COPY --chown=appuser:appuser --from=builder /app/main /app/main

USER appuser

ENTRYPOINT ["/app/main"]
