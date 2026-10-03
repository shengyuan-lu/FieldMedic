FROM golang:1.27 AS build
WORKDIR /src
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /fieldmedic ./cmd/fieldmedic

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /fieldmedic /fieldmedic
ENTRYPOINT ["/fieldmedic"]
