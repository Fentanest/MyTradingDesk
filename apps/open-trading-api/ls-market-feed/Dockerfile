FROM golang:1.22-alpine@sha256:1699c10032ca2582ec89a24a1312d986a3f094aed3d5c1147b19880afe40e052 AS build
ARG VCS_REF="unversioned"
WORKDIR /src/ls-market-feed
COPY ls-market-feed/go.mod ls-market-feed/go.sum ./
COPY api-gateway-go/ /src/api-gateway-go/
COPY order-guard-go/ /src/order-guard-go/
COPY pkg/svckit/ /src/pkg/svckit/
RUN go mod download
COPY ls-market-feed/ ./
RUN CGO_ENABLED=0 go build -ldflags "-X main.buildRevision=${VCS_REF}" -o /out/ls-market-feed ./...

FROM alpine:3.20@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc
ARG VCS_REF="unversioned"
LABEL org.opencontainers.image.revision="${VCS_REF}"
ENV IMAGE_REVISION=${VCS_REF}
# tzdata: the session model resolves Asia/Seoul (KST) at runtime.
RUN apk add --no-cache ca-certificates wget tzdata
RUN addgroup -g 65532 feed && adduser -D -H -u 65532 -G feed feed
COPY --from=build /out/ls-market-feed /usr/local/bin/ls-market-feed
# Existing reader validates these same contracts at runtime.
COPY contracts/candle-slot-contract.json contracts/domestic-session-contract.json contracts/us-session-contract.json /app/contracts/
COPY contracts/calendar-projection-contract.json /app/contracts/
COPY contracts/wts-calendar-history-frozen-20261019.json /app/contracts/
COPY contracts/official-calendar-v1.schema.json /app/contracts/
COPY contracts/fixtures/official-calendar/catalog.json contracts/fixtures/official-calendar/source-manifest.json /app/contracts/fixtures/official-calendar/
USER 65532:65532
EXPOSE 8010
HEALTHCHECK --interval=20s --timeout=5s --retries=5 --start-period=15s \
    CMD wget -qO- "http://127.0.0.1:${LS_FEED_HEALTH_PORT:-8010}/health/ready" || exit 1
ENTRYPOINT ["ls-market-feed"]
