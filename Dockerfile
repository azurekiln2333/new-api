FROM oven/bun:1.4.4@sha256:1d22548f177f4ff38e0c15baa3c2c46c6c2060ba2d1bc573bb4720b407548f1d AS builder

WORKDIR /build/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY ./web ./
COPY ./relaykit/dto/channel_429_avoid.json /build/relaykit/dto/channel_429_avoid.json
COPY ./VERSION /build/VERSION
RUN DISABLE_ESLINT_PLUGIN='true' VITE_REACT_APP_VERSION=$(cat /build/VERSION) bun run build

FROM golang:1.26.10-alpine@sha256:9ce231b28998b32e116927c61aa5c406183061d4f3f2d61b292c88e7f6bdf7ca AS builder2
ENV GO111MODULE=on CGO_ENABLED=0 GOWORK=off

ARG TARGETOS
ARG TARGETARCH
ARG UPDATE_SOURCE_REPOSITORY
ENV GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH:-amd64}
ENV GOEXPERIMENT=greenteagc

WORKDIR /build

ADD go.mod go.sum ./
# relaykit and tokenkit are local submodules referenced via replace; their
# go.mod files must be present for go mod download to resolve the main module graph.
ADD relaykit/go.mod ./relaykit/go.mod
ADD tokenkit/go.mod ./tokenkit/go.mod
RUN go mod download

COPY . .
COPY --from=builder /build/web/dist ./web/dist
RUN go build -pgo="$(go list -m -f '{{.Dir}}' github.com/MoeForge/moejs)/default.pgo" -ldflags "-s -w -X 'github.com/QuantumNous/new-api/common.Version=$(cat VERSION)' -X 'github.com/QuantumNous/new-api/setting/system_setting.UpdateSourceBuildDefaultRepository=${UPDATE_SOURCE_REPOSITORY}'" -o new-api
RUN go build -pgo="$(go list -m -f '{{.Dir}}' github.com/MoeForge/moejs)/default.pgo" -ldflags "-s -w -X 'github.com/QuantumNous/new-api/common.Version=$(cat VERSION)' -X 'github.com/QuantumNous/new-api/setting/system_setting.UpdateSourceBuildDefaultRepository=${UPDATE_SOURCE_REPOSITORY}'" -o usage-statistics ./cmd/usage-statistics

# Managed Mihomo kernel is an opt-in, official multi-arch upstream image pinned
# to an exact digest. The fixed tag keeps it reachable for the fork's
# linux/amd64 and linux/arm64 release matrix; the digest pins the binary.
FROM metacubex/mihomo:v1.19.35@sha256:7f176a7a6d3f7b6a96aef3c3c811962c58e95e2508f30f6d5fc4a1d9f5936c40 AS mihomo

FROM debian:bookworm-slim@sha256:f06537653ac770703bc45b4b113475bd402f451e85223f0f2837acbf89ab020a

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata libasan8 wget \
    && rm -rf /var/lib/apt/lists/* \
    && update-ca-certificates

COPY --from=builder2 /build/new-api /build/usage-statistics /
COPY --from=mihomo /mihomo /usr/local/bin/mihomo
COPY LICENSE NOTICE THIRD-PARTY-LICENSES.md /licenses/
RUN chmod 0755 /usr/local/bin/mihomo \
    && mkdir -p /var/lib/new-api/mihomo \
    && chmod 0700 /var/lib/new-api/mihomo
EXPOSE 3000
WORKDIR /data
ENTRYPOINT ["/new-api"]
