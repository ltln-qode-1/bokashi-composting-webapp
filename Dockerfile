# syntax=docker/dockerfile:1
# Single image for the fleet deploy: Next.js web app + Go API in one container.
# Build context: repo root.
# The build stages mirror apps/web/Dockerfile and apps/api/Dockerfile; keep them in sync.

FROM --platform=$BUILDPLATFORM node:22-alpine AS web-base
ENV COREPACK_ENABLE_DOWNLOAD_PROMPT=0 \
    NEXT_TELEMETRY_DISABLED=1 \
    PNPM_HOME=/pnpm
RUN corepack enable
WORKDIR /repo

FROM web-base AS web-deps
ARG TARGETARCH
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml ./
COPY apps/web/package.json apps/web/
COPY packages/contracts/package.json packages/contracts/
RUN --mount=type=cache,id=pnpm-store,target=/pnpm/store \
    pnpm config set store-dir /pnpm/store && \
    case "$TARGETARCH" in amd64) cpu=x64 ;; *) cpu="$TARGETARCH" ;; esac && \
    node -e 'const f="package.json",p=require("./"+f);p.pnpm={...p.pnpm,supportedArchitectures:{os:["linux"],libc:["musl"],cpu:[process.argv[1]]}};require("fs").writeFileSync(f,JSON.stringify(p,null,2))' "$cpu" && \
    pnpm install --frozen-lockfile --filter web...

FROM web-deps AS web-build
COPY packages/contracts packages/contracts
COPY apps/web apps/web
RUN pnpm --filter web build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS api-build
ARG TARGETOS
ARG TARGETARCH
WORKDIR /src
COPY apps/api/go.mod apps/api/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY apps/api/ ./
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/api ./cmd/api

FROM node:22-alpine AS runner
ENV NODE_ENV=production \
    NEXT_TELEMETRY_DISABLED=1 \
    PORT=3000 \
    HOSTNAME=0.0.0.0 \
    API_INTERNAL_URL=http://127.0.0.1:8080
WORKDIR /app
COPY --from=web-build --chown=node:node /repo/apps/web/.next/standalone ./
COPY --from=web-build --chown=node:node /repo/apps/web/.next/static ./apps/web/.next/static
COPY --from=web-build --chown=node:node /repo/apps/web/public ./apps/web/public
COPY --from=api-build /out/api /usr/local/bin/api
COPY deploy/entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod 755 /usr/local/bin/entrypoint.sh /usr/local/bin/api
USER node
EXPOSE 3000
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
