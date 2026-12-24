FROM golang:1.27.5-bookworm AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/hq ./cmd/hq

FROM golang:1.27.5-bookworm
ARG CLAUDE_VERSION=2.1.325
# python3 runs .github/scripts/check-comments, which CI's script calls. tzdata holds the time zone TZ names, which the
# pages show times in and the evening digest goes by. Chromium and a font draw a repository's pages for its screens script.
RUN apt-get update \
 && apt-get install -y --no-install-recommends git openssh-client curl ca-certificates make gcc python3 tzdata \
    chromium fonts-dejavu-core \
 && rm -rf /var/lib/apt/lists/*
# The installer puts claude under $HOME, so give it a home outside the user's own, which a volume covers.
RUN HOME=/opt/claude bash -c 'curl -fsSL https://claude.ai/install.sh | bash -s "$0"' "$CLAUDE_VERSION" \
 && ln -s /opt/claude/.local/bin/claude /usr/local/bin/claude \
 && chmod -R a+rX /opt/claude \
 && claude --version
# gh opens and merges each task's pull request. The checksum is GitHub's own for this release.
ARG GH_VERSION=2.104.0
ARG GH_SHA256=98cb101ad87dbbd3f6b2f2bfcbd43197ccd07643140121d8a9cfaa91eadbc24e
RUN curl -fsSLo /tmp/gh.tar.gz "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_linux_amd64.tar.gz" \
 && echo "${GH_SHA256}  /tmp/gh.tar.gz" | sha256sum -c - \
 && tar -xzf /tmp/gh.tar.gz -C /tmp \
 && mv "/tmp/gh_${GH_VERSION}_linux_amd64/bin/gh" /usr/local/bin/gh \
 && rm -rf /tmp/gh.tar.gz "/tmp/gh_${GH_VERSION}_linux_amd64" \
 && gh --version
# Workers lint before they report, as a repository's CLAUDE.md may ask, and so does a repository's CI script that hq runs.
# The checksum is the release's own.
ARG GOLANGCI_LINT_VERSION=2.15.0
ARG GOLANGCI_LINT_SHA256=9b7fe6a6bf6334b98decf8d86b11415ea7889afdabdd1959fdce23af2a9ebcea
RUN curl -fsSLo /tmp/lint.tar.gz "https://github.com/golangci/golangci-lint/releases/download/v${GOLANGCI_LINT_VERSION}/golangci-lint-${GOLANGCI_LINT_VERSION}-linux-amd64.tar.gz" \
 && echo "${GOLANGCI_LINT_SHA256}  /tmp/lint.tar.gz" | sha256sum -c - \
 && tar -xzf /tmp/lint.tar.gz -C /tmp \
 && mv "/tmp/golangci-lint-${GOLANGCI_LINT_VERSION}-linux-amd64/golangci-lint" /usr/local/bin/golangci-lint \
 && rm -rf /tmp/lint.tar.gz "/tmp/golangci-lint-${GOLANGCI_LINT_VERSION}-linux-amd64" \
 && golangci-lint version
# bws makes the secrets workers ask for in the user's Bitwarden. The checksum is the release's own.
ARG BWS_VERSION=2.1.0
ARG BWS_SHA256=f59ee150e42b82128d437087e9bac920053c6bfddcb960d20ce9386e5ac9bba6
RUN curl -fsSLo /tmp/bws.zip "https://github.com/bitwarden/sdk-sm/releases/download/bws-v${BWS_VERSION}/bws-x86_64-unknown-linux-musl-${BWS_VERSION}.zip" \
 && echo "${BWS_SHA256}  /tmp/bws.zip" | sha256sum -c - \
 && python3 -m zipfile -e /tmp/bws.zip /usr/local/bin \
 && chmod 755 /usr/local/bin/bws \
 && rm /tmp/bws.zip \
 && bws --version
COPY --from=build /out/hq /usr/local/bin/hq
RUN useradd --create-home --uid 1000 --shell /bin/bash smantic
USER smantic
WORKDIR /home/smantic
ENV HOME=/home/smantic GOTOOLCHAIN=local DISABLE_AUTOUPDATER=1
ENTRYPOINT ["hq"]
