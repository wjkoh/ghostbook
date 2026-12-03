# syntax=docker/dockerfile:1
FROM golang:1.26 AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify

COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/ghostbook ./cmd/ghostbook \
    && mkdir -p /out/data

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/ghostbook /usr/local/bin/ghostbook
COPY --from=builder --chown=65532:65532 --chmod=0700 /out/data /data

USER 65532:65532
ENV GHOSTBOOK_ADDR=:8090 \
    GHOSTBOOK_DATA_DIR=/data

EXPOSE 8090
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/ghostbook"]
