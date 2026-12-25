# syntax=docker/dockerfile:1.7

# 1. 의존성 설치 단계 (deps)
FROM node:20-alpine@sha256:fb4cd12c85ee03686f6af5362a0b0d56d50c58a04632e6c0fb8363f609372293 AS deps
RUN apk add --no-cache libc6-compat
WORKDIR /app
COPY package.json package-lock.json* ./
RUN \
  if [ -f package-lock.json ]; then npm ci; \
  else npm install; \
  fi

# 2. 빌드 단계 (builder)
FROM node:20-alpine@sha256:fb4cd12c85ee03686f6af5362a0b0d56d50c58a04632e6c0fb8363f609372293 AS builder
WORKDIR /app
COPY --from=deps /app/node_modules ./node_modules
COPY . .

ARG NEXT_PUBLIC_API_URL=""
# 단일 포트 게이트웨이 아래 경로. 빈 값이면 종전처럼 루트에서 돈다.
ARG NEXT_PUBLIC_BASE_PATH=""
# 게이트웨이를 거치면 WebSocket 도 같은 포트로 온다(2997 직결 아님).
ARG NEXT_PUBLIC_SAME_ORIGIN_WS=""
# 백테스트 링크 주소. 비우면 현재 접속 호스트의 :8081/backtest/ 로 유도한다.
ARG NEXT_PUBLIC_BACKTEST_URL=""
ARG NEXT_PUBLIC_APP_FLAVOR="builder"
ARG NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND="dry-run"
ARG NEXT_PUBLIC_WATCH_BOT_API_PREFIX="/api/auto-trading/dry-run"
ARG NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS="evaluation"
ARG NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT="0"
ARG NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT="0"
ARG API_GATEWAY_PROXY_TARGET="http://api-gateway:2997"
ENV NEXT_PUBLIC_API_URL=$NEXT_PUBLIC_API_URL
ENV NEXT_PUBLIC_BASE_PATH=$NEXT_PUBLIC_BASE_PATH
ENV NEXT_PUBLIC_SAME_ORIGIN_WS=$NEXT_PUBLIC_SAME_ORIGIN_WS
ENV NEXT_PUBLIC_BACKTEST_URL=$NEXT_PUBLIC_BACKTEST_URL
ENV NEXT_PUBLIC_APP_FLAVOR=$NEXT_PUBLIC_APP_FLAVOR
ENV NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND=$NEXT_PUBLIC_WATCH_BOT_WORKSPACE_KIND
ENV NEXT_PUBLIC_WATCH_BOT_API_PREFIX=$NEXT_PUBLIC_WATCH_BOT_API_PREFIX
ENV NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS=$NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS
ENV NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT=$NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT
ENV NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT=$NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT
ENV API_GATEWAY_PROXY_TARGET=$API_GATEWAY_PROXY_TARGET
ENV NEXT_TELEMETRY_DISABLED=1

# public/ 디렉터리가 소스에 없으면 빈 디렉터리 생성 (runner의 COPY 안전 보장)
RUN mkdir -p public

RUN npm run build

# 3. 런타임 이미지 (runner, Next.js standalone)
FROM node:20-alpine@sha256:fb4cd12c85ee03686f6af5362a0b0d56d50c58a04632e6c0fb8363f609372293 AS runner
ARG VCS_REF="unversioned"
LABEL org.opencontainers.image.revision="${VCS_REF}"
WORKDIR /app

ENV NODE_ENV=production
ENV NEXT_TELEMETRY_DISABLED=1

RUN addgroup --system --gid 1001 nodejs \
  && adduser --system --uid 1001 nextjs

# standalone 산출물과 정적 자원 복사 (nextjs:nodejs 소유)
COPY --from=builder /app/public ./public
COPY --from=builder --chown=nextjs:nodejs /app/.next/standalone ./
COPY --from=builder --chown=nextjs:nodejs /app/.next/static ./.next/static

USER nextjs

EXPOSE 3000
ENV PORT=3000
ENV HOSTNAME=0.0.0.0

CMD ["node", "server.js"]
