# syntax=docker/dockerfile:1

# Two runtime images from one Dockerfile:
#   --target api     static binary on distroless, no shell, no Python
#   --target worker  adds the toolsentry and injecteval scanners
# The API never runs a scanner, so it does not carry their attack surface.
#
# The scanners are pinned to releases, so rebuilding a commit gives the same
# scan results. CI installs the versions named here for the end-to-end tests.

ARG GO_VERSION=1.26
ARG PYTHON_VERSION=3.12

FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/scanhub ./cmd/scanhub

FROM golang:${GO_VERSION}-alpine AS toolsentry
ARG TOOLSENTRY_VERSION=v0.7.0
RUN --mount=type=cache,target=/go/pkg/mod \
    CGO_ENABLED=0 GOBIN=/out go install -trimpath -ldflags "-s -w" \
    github.com/roei10101/toolsentry/cmd/toolsentry@${TOOLSENTRY_VERSION}

FROM gcr.io/distroless/static-debian12:nonroot AS api
COPY --from=build /out/scanhub /usr/local/bin/scanhub
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/scanhub"]
CMD ["serve"]

FROM python:${PYTHON_VERSION}-slim AS worker
ARG INJECTEVAL_REF=v0.3.0
RUN pip install --no-cache-dir \
        "injecteval @ https://github.com/roei10101/injecteval/archive/${INJECTEVAL_REF}.tar.gz" \
    && useradd --system --uid 10001 --create-home scanhub
COPY --from=toolsentry /out/toolsentry /usr/local/bin/toolsentry
COPY --from=build /out/scanhub /usr/local/bin/scanhub
USER scanhub
ENTRYPOINT ["/usr/local/bin/scanhub"]
CMD ["worker"]
