# syntax=docker/dockerfile:1
# The conformance runner and fake server. Build from the repository root:
#   docker build -f conformance/Dockerfile .
FROM --platform=$BUILDPLATFORM golang:1.26 AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/toggler-conformance ./conformance/cmd/toggler-conformance

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/toggler-conformance /toggler-conformance
EXPOSE 8081 8082
USER nonroot:nonroot
ENTRYPOINT ["/toggler-conformance"]
CMD ["serve", "--sdk-addr", ":8081", "--control-addr", ":8082"]
