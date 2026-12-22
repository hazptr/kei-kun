# The image reader (ADR 0028): `docker build ocr`. The models are fetched here, checked against
# their SHA-256; at run time it needs no network.
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
WORKDIR /src
COPY models.sh ./
RUN ./models.sh /out/models
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY internal/ internal/
ARG VERSION=dev
ARG TARGETOS TARGETARCH
# The engine's SIMD kernels are a Go experiment: without it the build fails.
ENV GOEXPERIMENT=simd CGO_ENABLED=0
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/kei-kun-ocr .
# The licence of every module in the binary, and Go's; the models are Apache-2.0, as GoMLX is.
RUN go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' . | sort -u | while read -r path dir; do \
		mkdir -p "/out/licenses/$path" && cp "$dir"/LICENSE* "/out/licenses/$path/" || exit 1; \
	done \
	&& mkdir -p /out/licenses/go /out/licenses/models \
	&& cp "$(go env GOROOT)/LICENSE" /out/licenses/go/ \
	&& cp /out/licenses/github.com/gomlx/gomlx/LICENSE* /out/licenses/models/
# The socket's directory, owned by nonroot: an empty named volume mounted there takes its owner
# and mode, from this image or the bot's.
RUN mkdir -p -m 0700 /out/run/ocr

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/kei-kun-ocr /kei-kun-ocr
COPY --from=build /out/models /models
COPY --from=build /out/licenses /licenses
COPY --from=build --chown=65532:65532 /out/run/ocr /run/ocr
USER nonroot:nonroot
ENTRYPOINT ["/kei-kun-ocr"]
