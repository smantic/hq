FROM golang:1.27.3-bookworm AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/hq ./cmd/hq

FROM golang:1.27.3-bookworm
ARG CLAUDE_VERSION=2.1.325
RUN apt-get update \
 && apt-get install -y --no-install-recommends git openssh-client curl ca-certificates make gcc \
 && rm -rf /var/lib/apt/lists/*
# The installer puts claude under $HOME, so give it a home outside the user's own, which a volume covers.
RUN HOME=/opt/claude bash -c 'curl -fsSL https://claude.ai/install.sh | bash -s "$0"' "$CLAUDE_VERSION" \
 && ln -s /opt/claude/.local/bin/claude /usr/local/bin/claude \
 && chmod -R a+rX /opt/claude \
 && claude --version
COPY --from=build /out/hq /usr/local/bin/hq
RUN useradd --create-home --uid 1000 --shell /bin/bash smantic
USER smantic
WORKDIR /home/smantic
ENV HOME=/home/smantic GOTOOLCHAIN=local DISABLE_AUTOUPDATER=1
ENTRYPOINT ["hq"]
