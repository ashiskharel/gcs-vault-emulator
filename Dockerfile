# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS builder
WORKDIR /src

COPY go.mod ./
COPY . .

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test ./...
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o /out/gcs-vault-emulator .

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=builder /out/gcs-vault-emulator /app/gcs-vault-emulator

ENV PORT=4443
ENV DATA_DIR=/data
EXPOSE 4443

USER nonroot:nonroot
ENTRYPOINT ["/app/gcs-vault-emulator"]
