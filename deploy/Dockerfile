# Build from the repository root:
#   docker build -f deploy/Dockerfile -t dolphin-hub .
#
# Multi-platform builds (docker buildx --platform linux/amd64,linux/arm64)
# compile on the build machine's own platform and cross-compile for the
# target, which is much faster than emulating it.

# HUB_RUNTIME_IMAGE is the image the hub runs in. The default runs as an
# unprivileged user. Hosts that mount a fresh, root-owned disk at /data,
# such as Render, need gcr.io/distroless/static-debian12 instead, which
# runs as root, or the hub cannot write there; render.yaml sets it.
# Images are pinned by digest, so that a tag someone moves changes nothing
# here; Dependabot proposes new digests.
ARG HUB_RUNTIME_IMAGE=gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab

FROM --platform=$BUILDPLATFORM golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG TARGETOS=linux
ARG TARGETARCH
RUN export GOOS=$TARGETOS GOARCH=$TARGETARCH \
 && CGO_ENABLED=0 go build -trimpath \
      -ldflags="-s -w -X github.com/manab-pr/dolphin/internal/bootstrap.Version=${VERSION}" \
      -o /out/hub ./cmd/hub \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/dolphin ./cmd/dolphin \
 && mkdir -p /out/data

# A minimal image with no shell, by default running as an unprivileged user.
FROM ${HUB_RUNTIME_IMAGE}
COPY --from=build /out/hub /out/dolphin /usr/local/bin/
# The data directory must exist and belong to the nonroot user, so that a
# fresh named volume mounted here is writable.
COPY --from=build --chown=65532:65532 /out/data /data
ENV DOLPHIN_DATA_DIR=/data
EXPOSE 8080
# The image has no shell, so the hub checks itself.
HEALTHCHECK --interval=10s --timeout=5s --start-period=10s --retries=6 CMD ["/usr/local/bin/hub", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/hub"]
CMD ["serve"]
