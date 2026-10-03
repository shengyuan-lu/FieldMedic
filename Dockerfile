FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
      -o /out/fieldmedic ./cmd/fieldmedic \
 && mkdir -p /out/log

# distroless/static: no shell, no package manager; runs as uid 65532 (nonroot)
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/fieldmedic /usr/local/bin/fieldmedic
COPY --from=build --chown=65532:65532 /out/log /var/log/fieldmedic
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/fieldmedic"]
