FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/shengyuan-lu/fieldmedic/cli.Version=${VERSION}" -o /fieldmedic .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /fieldmedic /fieldmedic
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --start-interval=2s \
  CMD ["/fieldmedic", "healthcheck"]
ENTRYPOINT ["/fieldmedic"]
CMD ["agent"]
