FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/hq ./cmd/hq

FROM golang:1.27.5-bookworm@sha256:d545147393d9f53226bb60624f0f53a6173493c9d3eb456ec800e15b9152036e
ARG CLAUDE_VERSION=2.1.325
# python3 runs .github/scripts/check-comments, which CI's script calls. tzdata holds the time zone TZ names, which the
# pages show times in and the evening digest goes by. Chromium and a font draw a repository's pages for its screens script.
RUN apt-get update \
 && apt-get install -y --no-install-recommends git openssh-client curl ca-certificates make gcc python3 tzdata \
    chromium fonts-dejavu-core \
 && rm -rf /var/lib/apt/lists/*
# The checksum is linux-x64's in the release's own manifest.json, beside the binary.
ARG CLAUDE_SHA256=0dc4f4a9a165fc60746d7ae8489712e5fc352f1e7ad4eb22e7141bd0812eb0cf
RUN curl -fsSLo /tmp/claude "https://downloads.claude.ai/claude-code-releases/${CLAUDE_VERSION}/linux-x64/claude" \
 && echo "${CLAUDE_SHA256}  /tmp/claude" | sha256sum -c - \
 && install -m 755 /tmp/claude /usr/local/bin/claude \
 && rm /tmp/claude \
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
# Rust and Node build and test the repositories written in them, such as a crate and the page it serves. Nightly with
# rust-src builds WebAssembly that needs the standard library rebuilt, and `cargo +nightly` finds it by that name.
ARG RUSTUP_VERSION=1.29.4
ARG RUSTUP_SHA256=dd881cd289f588cae10e098b675fe77e2dc66cba7246a2ef2381f33a0f363c13
ARG RUST_VERSION=1.101.0
ARG RUST_NIGHTLY=nightly-2026-12-24
ENV RUSTUP_HOME=/opt/rust/rustup RUSTUP_AUTO_INSTALL=0
RUN curl -fsSLo /tmp/rustup-init "https://static.rust-lang.org/rustup/archive/${RUSTUP_VERSION}/x86_64-unknown-linux-gnu/rustup-init" \
 && echo "${RUSTUP_SHA256}  /tmp/rustup-init" | sha256sum -c - \
 && chmod 755 /tmp/rustup-init \
 && CARGO_HOME=/opt/rust/cargo /tmp/rustup-init -y -q --no-modify-path --profile minimal \
    --default-toolchain "$RUST_VERSION" -c clippy,rustfmt \
 && CARGO_HOME=/opt/rust/cargo /opt/rust/cargo/bin/rustup -q toolchain install "$RUST_NIGHTLY" --profile minimal -c rust-src \
 && ln -s "${RUST_NIGHTLY}-x86_64-unknown-linux-gnu" /opt/rust/rustup/toolchains/nightly-x86_64-unknown-linux-gnu \
 && rm /tmp/rustup-init \
 && chmod -R a+rX /opt/rust \
 && /opt/rust/cargo/bin/cargo --version && /opt/rust/cargo/bin/cargo +nightly --version
ARG NODE_VERSION=24.24.0
ARG NODE_SHA256=dde10a3a9dc4b3a942ecd0aef322dd9ed3ad869eebe7988cfba8101efd6ea937
RUN curl -fsSLo /tmp/node.tar.gz "https://nodejs.org/dist/v${NODE_VERSION}/node-v${NODE_VERSION}-linux-x64.tar.gz" \
 && echo "${NODE_SHA256}  /tmp/node.tar.gz" | sha256sum -c - \
 && mkdir /opt/node \
 && tar -xzf /tmp/node.tar.gz -C /opt/node --strip-components=1 \
 && rm /tmp/node.tar.gz \
 && /opt/node/bin/node --version
ENV PATH=/opt/rust/cargo/bin:/opt/node/bin:$PATH
# Playwright drives a browser for a repository's page tests, which find it through NODE_PATH as a global install.
ARG PLAYWRIGHT_VERSION=1.63.0
ENV NODE_PATH=/opt/node/lib/node_modules PLAYWRIGHT_BROWSERS_PATH=/opt/playwright
RUN npm install -g --no-fund --no-audit "playwright@${PLAYWRIGHT_VERSION}" \
 && npx playwright install --with-deps chromium \
 && rm -rf /var/lib/apt/lists/* \
 && chmod -R a+rX /opt/playwright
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
