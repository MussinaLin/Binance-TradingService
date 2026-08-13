# Build stage.
FROM golang:1.25-alpine AS build

WORKDIR /src

# Download dependencies first so a source-only change reuses this layer.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# CGO_ENABLED=0 produces a static binary that runs on a distroless base.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# Run stage: distroless has no shell and no package manager, which removes most
# of what an attacker could use after a compromise.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/server /server

USER nonroot:nonroot
# Documentation only — EXPOSE neither publishes nor restricts a port. The
# actual port comes from HTTP_PORT at runtime; 8080 is just its default, so
# there is nothing to change here when HTTP_PORT is overridden.
EXPOSE 8080

ENTRYPOINT ["/server"]
