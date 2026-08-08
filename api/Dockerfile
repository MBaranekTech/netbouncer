# syntax=docker/dockerfile:1

FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/netbouncer-api ./cmd/netbouncer-api

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /
COPY --from=build /out/netbouncer-api /netbouncer-api
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/netbouncer-api"]
