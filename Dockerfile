# syntax=docker/dockerfile:1
# GO_VERSION only picks the builder image. go.mod may ask for a newer
# toolchain, which Go downloads on demand (GOTOOLCHAIN=auto).
ARG GO_VERSION=1
FROM golang:${GO_VERSION} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/termiyou .

FROM alpine:3
RUN apk add --no-cache ca-certificates \
 && adduser -D -u 10001 termiyou \
 && mkdir /data && chown termiyou /data
COPY --from=build /out/termiyou /usr/local/bin/termiyou
USER termiyou
VOLUME /data
EXPOSE 8000
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s \
  CMD wget -q -O /dev/null http://127.0.0.1:8000/api/auth || exit 1
# Set through env (not CMD flags) so TERMIYOU_ADDR and TERMIYOU_DATA can be
# overridden by compose, docker run -e or an env file.
ENV TERMIYOU_ADDR=0.0.0.0:8000 TERMIYOU_DATA=/data
ENTRYPOINT ["termiyou"]
