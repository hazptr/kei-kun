# The dashboard SPA (ADR 0006 §12). Node's version is web/.node-version's; CI checks they match.
# Built on the runner's platform: its output is the same for every target.
FROM --platform=$BUILDPLATFORM node:26.15.0-trixie-slim AS web
WORKDIR /src/web
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
# pnpm at the version package.json's packageManager names, without install scripts.
RUN npm install --global --ignore-scripts "$(node -p "require('./package.json').packageManager")" \
	&& pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm exec vite build --outDir /out --emptyOutDir

# Only what the binary is built from, so a web/ edit leaves these layers cached.
# Cross-compiled on the runner's platform for the target's (release images: amd64 and arm64).
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY locales/ locales/
ARG VERSION=dev
ARG TARGETOS TARGETARCH
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/kei-kun ./cmd/kei-kun
# The attachment copies' mount point (ADR 0013 §16), owned by nonroot: an empty named volume
# mounted there takes its owner and mode.
RUN mkdir -p -m 0700 /out/data/attachments
# The image reader's socket (ADR 0028 §11): likewise, whichever image mounts the volume first.
RUN mkdir -p -m 0700 /out/run/ocr

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/kei-kun /kei-kun
COPY --from=web /out /web
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=build --chown=65532:65532 /out/run/ocr /run/ocr
USER nonroot:nonroot
ENTRYPOINT ["/kei-kun"]
