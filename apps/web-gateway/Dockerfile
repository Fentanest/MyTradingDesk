# syntax=docker/dockerfile:1.7
#
# 단일 진입 게이트웨이. 빌드 컨텍스트는 리포 루트다 — 입구 페이지가
# `frontend-shared/src/design` 의 토큰을 그대로 써야 하기 때문이다.
# 여기만 색을 따로 두면 여섯 화면 중 입구만 갈라진다.
FROM nginx:1.27-alpine

ARG VCS_REF="unversioned"
LABEL org.opencontainers.image.revision="${VCS_REF}"

COPY apps/web-gateway/nginx.conf /etc/nginx/conf.d/default.conf
COPY apps/web-gateway/html/ /usr/share/nginx/html/
COPY apps/open-trading-api/frontend-shared/src/design/ /usr/share/nginx/html/_gateway/design/
# AUTH-04: /_gateway/design/* is session-protected, so the public login stylesheet
# carries the same tokens and primitives, prepended at build time (no copied values).
RUN cat /usr/share/nginx/html/_gateway/design/tokens.css /usr/share/nginx/html/_gateway/design/primitives.css \
      /usr/share/nginx/html/login.css > /usr/share/nginx/html/login.built.css \
 && mv /usr/share/nginx/html/login.built.css /usr/share/nginx/html/login.css

EXPOSE 8080

HEALTHCHECK --interval=20s --timeout=5s --retries=5 --start-period=10s \
  CMD wget -q -O /dev/null http://127.0.0.1:8080/health/live || exit 1
