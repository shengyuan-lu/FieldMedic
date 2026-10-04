FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/shengyuan-lu/fieldmedic/cli.Version=${VERSION}" -o /fieldmedic .
# The agent stops runaway processes of any user, which takes CAP_KILL. It goes on a
# separate copy so the injector, run from /fieldmedic, never holds it.
RUN apt-get update -qq && apt-get install -y -qq libcap2-bin >/dev/null && \
  cp /fieldmedic /fieldmedic-agent && setcap cap_kill=ep /fieldmedic-agent

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /fieldmedic /fieldmedic-agent /
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --start-interval=2s \
  CMD ["/fieldmedic", "healthcheck"]
ENTRYPOINT ["/fieldmedic"]
CMD ["agent"]
