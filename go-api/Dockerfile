FROM --platform=$BUILDPLATFORM golang:1.25.4-bookworm@sha256:e17419604b6d1f9bc245694425f0ec9b1b53685c80850900a376fb10cb0f70cb AS build
WORKDIR /src
ENV GOTOOLCHAIN=local CGO_ENABLED=0
ARG GOPROXY=https://proxy.golang.org,direct
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
ARG TARGETARCH
RUN GOOS=linux GOARCH=$TARGETARCH go build -tags=timetzdata -mod=readonly -buildvcs=false \
    -trimpath -ldflags="-s -w -buildid=" -o /out/ ./cmd/api ./cmd/worker ./cmd/migrate

FROM alpine:3.20@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc AS runtime
RUN mkdir -p /app/storage && chown 10001:10001 /app/storage
WORKDIR /app
ENV HOME=/tmp OPENDAL_FS_ROOT=/app/storage
USER 10001:10001

FROM runtime AS worker
COPY --from=build /out/worker /app/worker
ENTRYPOINT ["/app/worker"]

FROM runtime AS api
COPY --from=build /out/api /out/migrate /app/
EXPOSE 5001
ENTRYPOINT ["/app/api"]
