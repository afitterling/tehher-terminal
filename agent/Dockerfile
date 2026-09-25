# Multi-stage build for a self-contained, runnable termctl-agent image.
#   docker build -t termctl-agent:test ./agent
#   docker run --rm -p 7681:7681 termctl-agent:test
# The pairing code is printed to the container logs on startup.

FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/termctl-agent ./cmd/termctl-agent

FROM debian:bookworm-slim
# bash: the agent spawns a login shell. ca-certificates: TLS hygiene.
RUN apt-get update \
    && apt-get install -y --no-install-recommends bash ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/termctl-agent /usr/local/bin/termctl-agent

# Cert + token store live here; mount a volume to persist pairings across runs.
ENV HOME=/root
EXPOSE 7681

ENTRYPOINT ["termctl-agent"]
CMD ["--port", "7681"]
