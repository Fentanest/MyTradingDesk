FROM python:3.14-slim@sha256:03d49e06b761277805c529646a538515c22d7b1e2240fc62b704b0e027a2ae2e AS builder

ENV PYTHONDONTWRITEBYTECODE=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1 \
    PIP_DEFAULT_TIMEOUT=120 \
    PIP_RETRIES=10

RUN python -m venv /opt/venv
ENV PATH="/opt/venv/bin:$PATH"

WORKDIR /build
COPY apps/py-shared /build/apps/py-shared
COPY apps/tradingagents /build/apps/tradingagents
# A transient pypi read-timeout on httpcore made pip backtrack httpx/anthropic and fail
# with a misleading "ResolutionImpossible". Longer timeout + retries (env above + flags)
# survive slow pypi; this is not a real version conflict.
RUN pip install --no-cache-dir --timeout 120 --retries 10 /build/apps/py-shared /build/apps/tradingagents

FROM python:3.14-slim@sha256:03d49e06b761277805c529646a538515c22d7b1e2240fc62b704b0e027a2ae2e

ARG VCS_REF="unversioned"
LABEL org.opencontainers.image.revision="${VCS_REF}"

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PORT=2999 \
    HOME=/home/appuser

COPY --from=builder /opt/venv /opt/venv
ENV PATH="/opt/venv/bin:$PATH"

RUN apt-get update \
 && apt-get install -y --no-install-recommends gosu \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --create-home appuser \
 && install -d -m 0755 -o appuser -g appuser /app/data
WORKDIR /home/appuser/app

COPY --from=builder --chown=appuser:appuser /build/apps/tradingagents .
COPY apps/tradingagents/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh

RUN chmod +x /usr/local/bin/docker-entrypoint.sh

EXPOSE 2999

ENTRYPOINT ["docker-entrypoint.sh"]
CMD ["tradingagents-web"]
