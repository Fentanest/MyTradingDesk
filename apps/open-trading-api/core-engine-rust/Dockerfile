# syntax=docker/dockerfile:1.7
FROM rust:1.95-slim-bookworm@sha256:d7482085ff5b415f84dba5647ae71606650bdef00db7aeb69f4b3d170c3e4082 AS builder

# reqwest는 rustls-tls 사용 (openssl 빌드 의존성 제거)
RUN apt-get update \
    && apt-get install -y --no-install-recommends pkg-config ca-certificates \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /usr/src/app

# 1단계: 의존성 캐시용 더미 빌드 (Cargo.toml 변경 시에만 재실행)
COPY core-engine-rust/Cargo.toml core-engine-rust/Cargo.lock ./
RUN mkdir -p src \
    && echo "fn main() {}" > src/main.rs \
    && for f in ws parser indicators state dsl candle strategy master kis_rest kis_ws kis_auth kis_config; do : > src/$f.rs; done \
    && cargo build --release --locked --bin core-engine-rust \
    && rm -rf src target/release/deps/core_engine_rust* target/release/core-engine-rust*

# 2단계: 실제 소스 복사 후 빌드
COPY contracts/domestic-session-contract.json /usr/src/contracts/domestic-session-contract.json
COPY contracts/broker-stop-contract.json /usr/src/contracts/broker-stop-contract.json
COPY contracts/order-response-contract.json /usr/src/contracts/order-response-contract.json
COPY contracts/order-session-routing-contract.json /usr/src/contracts/order-session-routing-contract.json
COPY contracts/us-minute-chronological-parity-v1.json /usr/src/contracts/us-minute-chronological-parity-v1.json
COPY contracts/us-minute-daytime-inclusion-contract.json /usr/src/contracts/us-minute-daytime-inclusion-contract.json
COPY core-engine-rust/src ./src
RUN find src -name "*.rs" -exec touch {} + \
    && cargo build --release --locked --bin core-engine-rust

# 런타임 이미지
FROM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e

ARG VCS_REF="unversioned"
LABEL org.opencontainers.image.revision="${VCS_REF}"
ENV IMAGE_REVISION=${VCS_REF}

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata wget \
    && rm -rf /var/lib/apt/lists/*

ENV TZ=Asia/Seoul
WORKDIR /app

COPY --from=builder /usr/src/app/target/release/core-engine-rust .
COPY contracts/candle-slot-contract.json contracts/domestic-session-contract.json contracts/us-session-contract.json contracts/calendar-projection-contract.json /app/contracts/
COPY contracts/kis-us-reservation-contract.json contracts/us-broker-order-window-contract.json contracts/us-daily-settlement-contract.json /app/contracts/
COPY contracts/temporary-order-policy.json /app/contracts/temporary-order-policy.json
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

RUN chmod +x /usr/local/bin/runtime-entrypoint.sh && groupadd -g 1000 appuser && useradd -m -u 1000 -g 1000 -s /usr/sbin/nologin appuser && mkdir -p /app/data /home/appuser/.cache && chown -R 1000:1000 /app /opt/mytradingdesk /home/appuser
ENV HOME=/home/appuser
USER 1000:1000

EXPOSE 2998
ENTRYPOINT ["/usr/local/bin/runtime-entrypoint.sh"]
CMD ["./core-engine-rust"]
