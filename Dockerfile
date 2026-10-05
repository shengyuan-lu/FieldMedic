FROM golang:1.27 AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
# Compile the heavy dependencies in their own layer, keyed on go.sum, so a code
# change reuses them: the SQLite driver alone takes minutes. Same flags as below,
# or the build cache misses.
RUN go mod download && go build -trimpath modernc.org/sqlite \
  github.com/prometheus/client_golang/prometheus/promhttp github.com/prometheus/client_golang/prometheus/collectors
COPY . .
ARG VERSION=dev
RUN go build -trimpath -ldflags "-s -w -X github.com/shengyuan-lu/fieldmedic/cli.Version=${VERSION}" -o /fieldmedic .
# The agent stops runaway processes, lowers their priority and deletes or empties
# files of any user, which takes CAP_KILL, CAP_SYS_NICE, CAP_DAC_OVERRIDE and
# CAP_FOWNER; it reads other processes' open files and I/O counters, which takes
# CAP_SYS_PTRACE (it never traces anything), and the kernel log, CAP_SYSLOG.
# They go on a separate copy so the injector, run from /fieldmedic, never holds them.
RUN apt-get update -qq && apt-get install -y -qq libcap2-bin >/dev/null && \
  cp /fieldmedic /fieldmedic-agent && setcap cap_kill,cap_sys_nice,cap_dac_override,cap_fowner,cap_sys_ptrace,cap_syslog=ep /fieldmedic-agent

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /fieldmedic /fieldmedic-agent /
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --start-interval=2s \
  CMD ["/fieldmedic", "healthcheck"]
ENTRYPOINT ["/fieldmedic"]
CMD ["agent"]
