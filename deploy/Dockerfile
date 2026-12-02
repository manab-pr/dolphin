# Build from the repository root:
#   docker build -f deploy/Dockerfile -t dolphin-hub .

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath \
      -ldflags="-s -w -X github.com/manab-pr/dolphin/internal/bootstrap.Version=${VERSION}" \
      -o /out/hub ./cmd/hub \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/dolphin ./cmd/dolphin \
 && mkdir -p /out/data

# A minimal image with no shell, running as an unprivileged user.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/hub /out/dolphin /usr/local/bin/
# The data directory must exist and belong to the nonroot user, so that a
# fresh named volume mounted here is writable.
COPY --from=build --chown=65532:65532 /out/data /data
ENV DOLPHIN_DATA_DIR=/data
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/hub"]
CMD ["serve"]
