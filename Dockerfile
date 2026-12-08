# One Dockerfile for all programs; pick one with --target:
#
#   docker build --target gateway     -t kv-router/gateway .
#   docker build --target fakebackend -t kv-router/fakebackend .
#   docker build --target loadgen     -t kv-router/loadgen .   (also has tracegen)
#
# The build stage compiles every command once; each final image holds just
# its static binary on a minimal base image (no shell, runs as non-root).

FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
# Download modules in their own layer, so code changes don't redo it.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

FROM gcr.io/distroless/static-debian12:nonroot AS gateway
COPY --from=build /out/gateway /gateway
EXPOSE 8000
ENTRYPOINT ["/gateway"]

FROM gcr.io/distroless/static-debian12:nonroot AS fakebackend
COPY --from=build /out/fakebackend /fakebackend
EXPOSE 8000
ENTRYPOINT ["/fakebackend", "-addr", ":8000"]

# The debug variant adds a busybox shell, so one container can run
# tracegen and then loadgen.
FROM gcr.io/distroless/static-debian12:debug-nonroot AS loadgen
COPY --from=build /out/loadgen /out/tracegen /
WORKDIR /home/nonroot
ENTRYPOINT ["/loadgen"]
