FROM --platform=$BUILDPLATFORM golang:1.27.4-bookworm@sha256:ce59b41415e2524ae99926fe1f37ce48ba8c194dcbd2a56a65436cdcefa2bd34 AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify

COPY cmd/ ./cmd/
COPY internal/ ./internal/
ARG TARGETOS
ARG TARGETARCH
ARG STATFERRY_REVISION=""
# The build context excludes Git metadata. Accept only an exact lowercase
# commit SHA supplied by the caller; otherwise the image reports "dev".
RUN case "$STATFERRY_REVISION" in \
      "") ;; \
      *[!0-9a-f]*) echo "Invalid STATFERRY_REVISION" >&2; exit 1 ;; \
      *) [ "${#STATFERRY_REVISION}" -eq 40 ] || { echo "Invalid STATFERRY_REVISION" >&2; exit 1; } ;; \
    esac && \
    CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" \
    go build -mod=readonly -trimpath -buildvcs=false \
    -ldflags="-s -w -X main.buildRevision=$STATFERRY_REVISION" -o /out/statferry ./cmd/statferry

RUN install -d -m 0700 -o 10001 -g 10001 /out/state \
    && yaml_dir="$(go list -m -f '{{.Dir}}' go.yaml.in/yaml/v3)" \
    && install -Dm0644 "$yaml_dir/LICENSE" /out/licenses/yaml-LICENSE \
    && install -m0644 "$yaml_dir/NOTICE" /out/licenses/yaml-NOTICE \
    && install -m0644 /usr/share/common-licenses/Apache-2.0 /out/licenses/Apache-2.0 \
    && install -m0644 /usr/local/go/LICENSE /out/licenses/go-LICENSE \
    && install -m0644 /usr/local/go/PATENTS /out/licenses/go-PATENTS \
    && install -m0644 /usr/share/common-licenses/GPL-2 /out/licenses/GPL-2 \
    && install -m0644 /usr/share/doc/ca-certificates/copyright /out/licenses/ca-certificates-copyright

FROM scratch
COPY --from=build /out/statferry /usr/local/bin/statferry
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/licenses/ /usr/share/licenses/statferry/
COPY LICENSE THIRD_PARTY_NOTICES /usr/share/licenses/statferry/
COPY --from=build --chown=10001:10001 --chmod=0700 /out/state/ /var/lib/statferry/
COPY --from=build --chown=10001:10001 --chmod=0700 /out/state/ /var/lib/statferry-lan/
# Retain previous mount targets for existing deployment configurations.
COPY --from=build --chown=10001:10001 --chmod=0700 /out/state/ /var/lib/microfi/
COPY --from=build --chown=10001:10001 --chmod=0700 /out/state/ /var/lib/mikrounifi/

USER 10001:10001
STOPSIGNAL SIGTERM
ENTRYPOINT ["/usr/local/bin/statferry"]
CMD ["-config", "/run/config/config.yaml"]
