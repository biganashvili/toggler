# The load generator; see run.sh. The build context is the repository root.
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY loadtest ./loadtest
RUN CGO_ENABLED=0 go build -o /loadtest ./loadtest

FROM gcr.io/distroless/static-debian12
COPY --from=build /loadtest /loadtest
ENTRYPOINT ["/loadtest"]
