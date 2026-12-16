# Build a partir da raiz do repositório:
#   docker build -f relay/Dockerfile -t muse-wpp-relay .
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY tunnel ./tunnel
COPY relay ./relay
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/relay ./relay/cmd/muse-wpp-relay

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/relay /relay
ENV LISTEN=0.0.0.0:8787 BASE_PATH=/muse-wpp DATA_FILE=/data/devices.json TRUST_PROXY=1
VOLUME /data
EXPOSE 8787
USER nonroot
ENTRYPOINT ["/relay"]
