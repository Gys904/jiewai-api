FROM --platform=$BUILDPLATFORM node:24-bookworm AS builder

RUN npm install --global pnpm@12.25.1

WORKDIR /build
COPY VERSION ./
COPY web ./web
RUN sh web/build.sh

FROM golang:alpine AS builder2

RUN apk add --no-cache \
    gcc \
    musl-dev \
    sqlite-dev \
    build-base

ENV GO111MODULE=on \
    CGO_ENABLED=1 \
    GOOS=linux

WORKDIR /build

ADD go.mod go.sum ./
RUN go mod download

COPY . .
COPY --from=builder /build/web/build ./web/build

RUN go build -trimpath -ldflags "-s -w -linkmode external -extldflags '-static'" -o jiewai-api

FROM scratch AS update-package

COPY --from=builder2 /build/jiewai-api /jiewai-api-linux-amd64

FROM builder2 AS launcher-builder

RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o jiewai-launcher ./cmd/jiewai-launcher

FROM alpine:latest

RUN apk add --no-cache ca-certificates tzdata

COPY --from=builder2 /build/jiewai-api /
COPY --from=launcher-builder /build/jiewai-launcher /
COPY LICENSE /usr/share/licenses/jiewai/LICENSE

EXPOSE 3000
WORKDIR /data
ENTRYPOINT ["/jiewai-launcher"]