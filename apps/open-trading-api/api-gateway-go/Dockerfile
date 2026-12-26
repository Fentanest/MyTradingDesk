# syntax=docker/dockerfile:1.7
FROM golang:1.22-alpine@sha256:1699c10032ca2582ec89a24a1312d986a3f094aed3d5c1147b19880afe40e052 AS builder
# buildx 다중 아키텍처 빌드가 채우는 값(단일 빌드·구 빌더는 비어 amd64)
ARG TARGETARCH

RUN apk add --no-cache git ca-certificates tzdata

WORKDIR /src/api-gateway-go
ENV GOPROXY=https://proxy.golang.org,direct
ENV GOSUMDB=sum.golang.org

# go.mod 와 go.sum 만 먼저 복사해 의존성 레이어를 고정
COPY api-gateway-go/go.mod api-gateway-go/go.sum* ./
COPY order-guard-go/ /src/order-guard-go/
COPY pkg/svckit/ /src/pkg/svckit/
RUN go mod download

# 소스 복사
COPY api-gateway-go/ ./

# 정적 바이너리 빌드
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-amd64} \
    go build -mod=readonly -ldflags="-w -s" -o api-gateway .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH:-amd64} \
    go build -mod=readonly -ldflags="-w -s" -o portfolio-key-rotate ./cmd/portfolio-key-rotate

# 런타임 이미지
FROM alpine:3.20@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc

ARG VCS_REF="unversioned"
LABEL org.opencontainers.image.revision="${VCS_REF}"
ENV IMAGE_REVISION=${VCS_REF}

RUN apk add --no-cache ca-certificates tzdata
ENV TZ=Asia/Seoul

WORKDIR /app
COPY --from=builder /src/api-gateway-go/api-gateway ./
COPY --from=builder /src/api-gateway-go/portfolio-key-rotate ./
COPY contracts/temporary-order-policy.json /app/contracts/temporary-order-policy.json
COPY contracts/order-response-contract.json /app/contracts/order-response-contract.json
COPY contracts/cost-pricing-defaults.json /app/contracts/cost-pricing-defaults.json
COPY contracts/kr-etf-tax-type-codes.json /app/contracts/kr-etf-tax-type-codes.json
COPY contracts/candle-slot-contract.json contracts/domestic-session-contract.json contracts/us-session-contract.json contracts/us-broker-order-window-contract.json contracts/us-daily-settlement-contract.json contracts/calendar-projection-contract.json /app/contracts/
COPY contracts/wts-calendar-history-frozen-20261019.json /app/contracts/
COPY contracts/candle-slot-fixtures.json /app/contracts/
COPY contracts/official-calendar-v1.schema.json /app/contracts/
COPY contracts/fixtures/official-calendar/ /app/contracts/fixtures/official-calendar/
COPY contracts/intraday-evidence-v1.schema.json contracts/generated/intraday-evidence-policy-v1.json /app/contracts/
COPY contracts/index-observation-v1.schema.json /app/contracts/
COPY contracts/order-reconcile-v1.json /app/contracts/
COPY contracts/broker-stop-contract.json /app/contracts/
COPY contracts/order-session-routing-contract.json /app/contracts/
COPY contracts/us-minute-chronological-parity-v1.json /app/contracts/
COPY contracts/us-minute-daytime-inclusion-contract.json /app/contracts/
COPY docker/runtime-entrypoint.sh /usr/local/bin/runtime-entrypoint.sh
COPY backtester/templates /opt/mytradingdesk/default-templates

RUN chmod +x /usr/local/bin/runtime-entrypoint.sh && addgroup -g 1000 appuser && adduser -D -h /home/appuser -u 1000 -G appuser appuser && mkdir -p /app/data /home/appuser && chown -R 1000:1000 /app /opt/mytradingdesk /home/appuser
ENV HOME=/home/appuser
USER 1000:1000

EXPOSE 2997
ENTRYPOINT ["/usr/local/bin/runtime-entrypoint.sh"]
CMD ["./api-gateway"]
