# syntax=docker/dockerfile:1
# Builds on the runner's own platform and cross-compiles, so multi-arch builds
# (linux/amd64, linux/arm64) need no emulation.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG IMAGE=ghcr.io/magdyelsayyad/server-gate:latest
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X main.version=${VERSION} -X main.image=${IMAGE}" -o /out/gate ./cmd/gate

# distroless/static: CA certificates and tzdata, no shell or package manager.
# Runs as root because the Docker socket and the host's /proc need it; compose
# drops every capability and mounts the filesystem read-only.
FROM gcr.io/distroless/static-debian12
COPY --from=build /out/gate /gate
ENV GOMEMLIMIT=48MiB GOGC=75
EXPOSE 7070
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s CMD ["/gate", "healthcheck"]
ENTRYPOINT ["/gate"]
