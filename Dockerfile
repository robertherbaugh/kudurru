# syntax=docker/dockerfile:1.7
# Release images are built by goreleaser + ko (.goreleaser.yaml: distroless
# static, nonroot, linux/amd64 + linux/arm64, cosign-signed, SBOM). This
# Dockerfile is the equivalent for local builds and CI smoke tests:
#   docker build -t kudurru:dev .                  # release-shaped image
#   docker build --target debug -t kudurru:dev-debug .
# The distroless bases are pinned by their multi-arch index digest (the same
# digests as base_image in .goreleaser.yaml); bump both together. The layout
# is ko's: the binary at /ko-app/kudurru, /ko-app on PATH, so the supervisor
# images (images/*/Dockerfile) and the -hostnetwork variant
# (images/hostnetwork/Dockerfile) copy the same path from either image.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown
# Build tags. Only `make edge-check` sets one (licensetest: trust the throwaway
# key of internal/license/testdata so the supervisors can start); never publish
# an image built with a tag.
ARG GOTAGS=
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY . .
# The modules come from hack/go-modules.sh, which retries a transient proxy
# error, in the same RUN as the build: a fresh CI runner (or a pruned cache
# mount under a cached layer) has no modules, and the download is a no-op
# when the mount still holds them. The build itself is offline
# (GOPROXY=off), so it cannot fetch a module the download did not.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    hack/go-modules.sh download && \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH GOPROXY=off \
    go build -trimpath -tags "$GOTAGS" -ldflags "-s -w \
      -X github.com/robertherbaugh/kudurru/internal/version.Version=$VERSION \
      -X github.com/robertherbaugh/kudurru/internal/version.Commit=$COMMIT \
      -X github.com/robertherbaugh/kudurru/internal/version.Date=$DATE" \
    -o /out/kudurru ./cmd/kudurru
# The directories kudurru writes, owned by the runtime user: a fresh named
# volume (docker run -v kudurru-data:/var/lib/kudurru, compose) takes the
# owner and mode of the image's directory, and distroless has none, so the
# volume would come up root-owned and unwritable for uid 65532. The same as
# images/base/Dockerfile (the release images); hack/volume-check.sh.
RUN mkdir -p /out/var/lib/kudurru /out/var/lib/kudurru-querylog /out/var/lib/kudurru-local /out/run/kudurru \
 && chmod 0755 /out/var/lib/kudurru /out/var/lib/kudurru-querylog /out/var/lib/kudurru-local && chmod 1777 /out/run/kudurru \
 && chown 65532:65532 /out/var/lib/kudurru /out/var/lib/kudurru-querylog /out/var/lib/kudurru-local /out/run/kudurru

# -debug variant: the same binary on distroless's busybox image (a shell and
# nslookup for troubleshooting; dig is not part of distroless).
FROM gcr.io/distroless/static:debug-nonroot@sha256:3e7f48d714a3298b4df1a69fbc8809dd6fadd16c306838862fffc2895b168158 AS debug
COPY --from=build /out/kudurru /ko-app/kudurru
# The parents' contents: COPY of a directory creates the target 0755 and
# drops the 1777; this keeps the stage's owner and mode.
COPY --from=build /out/var/lib/ /var/lib/
COPY --from=build /out/run/ /run/
ENV PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/ko-app
USER 65532:65532
VOLUME ["/var/lib/kudurru"]
EXPOSE 53/udp 53/tcp 853/tcp 853/udp 443/tcp 443/udp 8080/tcp 8081/tcp 8082/tcp 8443/tcp 8443/udp 9153/tcp
HEALTHCHECK --interval=10s --timeout=3s --start-period=60s --retries=5 CMD ["kudurru", "health", "--ready"]
ENTRYPOINT ["/ko-app/kudurru"]
CMD ["serve"]

# Release-shaped image (the default target). uid 65532 binds :53 because
# Docker starts the container's unprivileged port range at 0 and the chart
# sets net.ipv4.ip_unprivileged_port_start=0 (docs/deploy/helm.md); no file
# capability is needed. Host networking cannot use that sysctl: the
# -hostnetwork variant adds cap_net_bind_service=+ep to this binary.
FROM gcr.io/distroless/static:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS release
COPY --from=build /out/kudurru /ko-app/kudurru
# The parents' contents: COPY of a directory creates the target 0755 and
# drops the 1777; this keeps the stage's owner and mode.
COPY --from=build /out/var/lib/ /var/lib/
COPY --from=build /out/run/ /run/
ENV PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/ko-app
USER 65532:65532
VOLUME ["/var/lib/kudurru"]
EXPOSE 53/udp 53/tcp 853/tcp 853/udp 443/tcp 443/udp 8080/tcp 8081/tcp 8082/tcp 8443/tcp 8443/udp 9153/tcp
HEALTHCHECK --interval=10s --timeout=3s --start-period=60s --retries=5 CMD ["kudurru", "health", "--ready"]
ENTRYPOINT ["/ko-app/kudurru"]
CMD ["serve"]
