# Nektar — Single-Binary Pure-Go Headless Rules Engine Image (Zero Node.js, Zero CGO, Zero Sidecars)

# Stage 1: Native Go 1.27 cross-compile for TARGETARCH (zero QEMU emulation slowdown)
FROM --platform=$BUILDPLATFORM golang:1.27-bookworm AS go-build
ARG TARGETARCH
ARG VERSION=0.1.0
ARG COMMIT=dev
ARG BUILD_DATE=unknown
WORKDIR /src
COPY go.mod go.sum ./
COPY contracts/internal/treesitterstub/ ./contracts/internal/treesitterstub/
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY pkg/ ./pkg/
COPY packaging/mcpb ./packaging/mcpb
RUN CGO_ENABLED=0 GOOS=linux GOARCH="${TARGETARCH}" \
    go build -trimpath -buildvcs=false \
      -ldflags="-s -w -buildid= -X github.com/kryptokrates/nektar-core/buildinfo.Version=${VERSION} -X github.com/kryptokrates/nektar-core/buildinfo.Commit=${COMMIT} -X github.com/kryptokrates/nektar-core/buildinfo.Date=${BUILD_DATE}" \
      -o /out/nektar ./cmd/nektar

# Stage 2: Minimal Alpine runtime (zero external sidecars)
FROM alpine:3.21
RUN apk add --no-cache ca-certificates wget \
 && adduser -D -u 10001 nektar \
 && mkdir -p /data /backups && chown nektar:nektar /data /backups
COPY --from=go-build /out/nektar /usr/local/bin/nektar
USER 10001:10001
ENV NEKTAR_DATA_DIR=/data NEKTAR_CONTAINER=1
EXPOSE 18420
VOLUME /data
LABEL io.modelcontextprotocol.server.name="io.github.kryptokrates/nektar"
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s \
  CMD wget -qO- http://127.0.0.1:18420/v1/health || exit 1
ENTRYPOINT ["/usr/local/bin/nektar"]
CMD ["serve"]
