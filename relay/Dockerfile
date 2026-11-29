FROM golang:1.27-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /relay .

FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=builder /relay /relay
# Mount the directory holding relay.toml and relay.local.toml here
WORKDIR /config
ENTRYPOINT ["/relay"]
