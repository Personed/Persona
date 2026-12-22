ARG NODE_IMAGE=node:24-bookworm-slim
ARG GO_IMAGE=golang:1.27-bookworm
ARG RUST_IMAGE=rust:1-bookworm
ARG WORK_IMAGE=node:24-bookworm-slim
FROM ${RUST_IMAGE} AS evidence
WORKDIR /evidence
COPY crates/persona-evidence/Cargo.toml crates/persona-evidence/Cargo.lock ./
COPY crates/persona-evidence/src ./src
RUN cargo build --release --locked

FROM ${GO_IMAGE} AS persona
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 go build -o /out/persona ./cmd/persona

FROM ${NODE_IMAGE} AS daemon
ARG TARGETARCH
WORKDIR /build
RUN npm pack @earendil-works/pi-env@1.4.0 && tar -xzf earendil-works-pi-env-1.4.0.tgz && node -e "const fs=require('fs');const arch={amd64:'x64',arm64:'arm64'}[process.env.TARGETARCH];if(!arch)throw Error('Unsupported work image architecture');fs.copyFileSync('package/bin/pi-env-linux-'+arch+'/pi-env','/build/pi-env')"
RUN npm install --prefix /opt/persona --omit=dev --no-audit --no-fund @modelcontextprotocol/sdk@1.32.1 @anthropic-ai/claude-agent-sdk@0.3.303 cross-spawn@7.0.6 proper-lockfile@4.1.2 agent-browser@0.39.4 zod@4.6.7 @trycua/cua-driver@0.37.0 fflate@0.8.2 @earendil-works/pi-coding-agent@1.4.0

FROM ${WORK_IMAGE}
ARG TARGETARCH
ARG CUA_VERSION=0.37.0
RUN apt-get update && apt-get install -y --no-install-recommends bash ca-certificates coreutils curl git python3 xvfb x11-utils dbus dbus-x11 openbox pcmanfm xcompmgr xterm chromium at-spi2-core libxi6 libxtst6 libxrandr2 libgtk-3-0 libnss3 libgbm1 libasound2 fonts-noto-cjk fonts-noto-color-emoji && rm -rf /var/lib/apt/lists/* && groupmod --new-name persona node && usermod --login persona --home /home/persona --move-home node
COPY --from=daemon --chmod=0755 /build/pi-env /usr/local/bin/pi-env
COPY --from=persona --chmod=0755 /out/persona /usr/local/bin/persona
COPY --from=evidence --chmod=0755 /evidence/target/release/persona-evidence /usr/local/bin/persona-evidence
COPY --from=daemon /opt/persona /opt/persona
RUN set -eu; \
	case "$TARGETARCH" in \
		amd64) cua_arch=x86_64; cua_sha256=c7ac376b10da7c207e510b2d90b88a9588bec9852a237962c273fe81b9cd5623 ;; \
		arm64) cua_arch=arm64; cua_sha256=879e8040a4ce24caeee34b2e4ac6119be01661082202919db1bcc1ab0b97e4c8 ;; \
		*) echo "unsupported work image architecture: $TARGETARCH" >&2; exit 1 ;; \
	esac; \
	curl --fail --location --silent --show-error --max-time 120 --output /tmp/cua-driver.tar.gz "https://github.com/trycua/cua/releases/download/cua-driver-rs-v${CUA_VERSION}/cua-driver-rs-${CUA_VERSION}-linux-${cua_arch}-binary.tar.gz"; \
	echo "$cua_sha256  /tmp/cua-driver.tar.gz" | sha256sum -c -; \
	mkdir -p /opt/persona/cua-driver; \
	tar -xzf /tmp/cua-driver.tar.gz -C /opt/persona/cua-driver; \
	rm /tmp/cua-driver.tar.gz; \
	ln -s /opt/persona/cua-driver/cua-driver /usr/local/bin/cua-driver
COPY packages/agent/src/harness/worker.mjs packages/agent/src/harness/account-environment.mjs packages/agent/src/harness/http-service.mjs packages/agent/src/harness/native-history.mjs packages/agent/src/harness/gateway.mjs packages/agent/src/harness/tool-results.mjs packages/agent/src/harness/browser-service.mjs packages/agent/src/harness/computer-service.mjs /opt/persona/
COPY packages/agent/src/harness/pi-auth.mjs packages/agent/src/harness/pi-tools.mjs /opt/persona/
COPY packages/agent/src/harness/native-mcp.mjs packages/agent/src/harness/mcp-client.mjs /opt/persona/
COPY deploy/licenses/pi.txt /usr/share/doc/pi/LICENSE
COPY packages/agent/src/harness/browser-view.mjs packages/agent/src/harness/desktop-view.mjs /opt/persona/
COPY packages/agent/src/harness/desktop-tools.mjs packages/agent/src/harness/desktop-driver.mjs /opt/persona/
COPY packages/agent/src/harness/cursor-theme.mjs packages/agent/src/harness/cursor.lottie /opt/persona/
COPY packages/agent/src/harness/browser-tools.mjs packages/agent/src/harness/browser-command.mjs /opt/persona/
COPY deploy/workspace.mjs /opt/persona/workspace.mjs
COPY deploy/licenses/mcp-sdk.txt deploy/licenses/cross-spawn.txt deploy/licenses/proper-lockfile.txt /usr/share/doc/persona/licenses/
COPY deploy/licenses/agent-browser.txt deploy/licenses/cua-driver.txt /usr/share/doc/persona/licenses/
COPY deploy/licenses/fflate.txt /usr/share/doc/persona/licenses/
ENV PATH=/opt/persona/node_modules/.bin:$PATH HOME=/home/persona DISPLAY=:99 XDG_RUNTIME_DIR=/tmp/persona-runtime DBUS_SESSION_BUS_ADDRESS=unix:path=/tmp/persona-desktop-bus AGENT_BROWSER_EXECUTABLE_PATH=/usr/bin/chromium AGENT_BROWSER_HEADED=1 AGENT_BROWSER_ARGS=--no-sandbox,--disable-dev-shm-usage DO_NOT_TRACK=1 CUA_TELEMETRY=0 AT_SPI_BUS=unix:path=/tmp/persona-runtime/at-spi/bus_99
USER 1000:1000
WORKDIR /home/persona
CMD ["node", "/opt/persona/workspace.mjs"]
