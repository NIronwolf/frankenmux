# The tools CI builds and tests with. scripts/ci.sh makes this image on the CI server and
# uses it again until this file, windows-cross-deps.sh or the quarter changes.
FROM golang:1.27 AS go

# Pinned: a newer Ubuntu brings another ffmpeg, which is a change to make on purpose.
FROM ubuntu:26.04
# A new value each quarter installs everything again, for the security fixes.
ARG QUARTER
RUN echo "$QUARTER" >/etc/ci-image-quarter && apt-get update && \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
      ca-certificates curl git g++ gcc make patch cmake pkg-config zstd ffmpeg \
      libwayland-dev libwayland-bin libxkbcommon-dev xorg-dev \
      gcc-mingw-w64-x86-64 g++-mingw-w64-x86-64 && \
    rm -rf /var/lib/apt/lists/*
COPY --from=go /usr/local/go /usr/local/go
# auto: if go.mod asks for a newer Go than this one, Go downloads it into the cache.
# count=1: tests always run. Go would show an old pass from the cache after ffmpeg changed.
ENV PATH=/usr/local/go/bin:$PATH GOTOOLCHAIN=auto GOFLAGS=-count=1 \
    GOMODCACHE=/cache/mod GOCACHE=/cache/build FRANKENMUX_WINDOWS_DEPS=/opt/windows-cross
COPY scripts/windows-cross-deps.sh /tmp/
RUN /tmp/windows-cross-deps.sh && rm -r /opt/windows-cross/download /tmp/windows-cross-deps.sh
