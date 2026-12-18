FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS go-base
FROM debian:bookworm-slim AS runtime
COPY --from=go-base /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
RUN sed -i 's|http://deb|https://deb|g; s/^Components: main$/Components: main non-free/' /etc/apt/sources.list.d/debian.sources && \
    printf '%s\n' 'deb https://deb.debian.org/debian bookworm-backports main' > /etc/apt/sources.list.d/backports.list && \
    apt-get -o Acquire::https::Verify-Peer=true update && \
    apt-get install -y --no-install-recommends ffmpeg ca-certificates libvips-tools libimage-exiftool-perl \
        libheif1/bookworm-backports libheif-plugin-libde265/bookworm-backports \
        $(if [ "$(dpkg --print-architecture)" = amd64 ]; then echo 'intel-media-va-driver-non-free i965-va-driver libmfx1'; fi) && \
    rm -rf /var/lib/apt/lists/*

FROM --platform=$BUILDPLATFORM node:24-bookworm-slim AS ui
WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN npm ci
COPY frontend ./
RUN npm run build

FROM go-base AS build
WORKDIR /src
COPY backend/go.* ./
ARG GOPROXY=https://proxy.golang.org,direct
RUN go mod download
COPY backend/ .
COPY --from=ui /src/backend/public ./public
ARG TARGETARCH
RUN --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH go build -tags nomsgpack -trimpath -ldflags="-s -w" -o /vac .

FROM runtime
COPY --from=build /vac /usr/local/bin/vac
COPY --chmod=755 docker-entrypoint.sh /usr/local/bin/vac-entrypoint
RUN command -v setpriv >/dev/null
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/vac-entrypoint"]
