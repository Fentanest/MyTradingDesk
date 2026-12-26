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
COPY apps/context-service /build/apps/context-service
# A transient pypi read-timeout would abort dependency resolution; longer timeout + retries
# survive slow pypi and match apps/tradingagents/Dockerfile.
RUN pip install --no-cache-dir --timeout 120 --retries 10 /build/apps/py-shared /build/apps/tradingagents /build/apps/context-service

FROM python:3.14-slim@sha256:03d49e06b761277805c529646a538515c22d7b1e2240fc62b704b0e027a2ae2e

ARG VCS_REF="unversioned"
LABEL org.opencontainers.image.revision="${VCS_REF}"

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PORT=8003

COPY --from=builder /opt/venv /opt/venv
ENV PATH="/opt/venv/bin:$PATH"

WORKDIR /app
RUN groupadd -g 1000 appuser && useradd -m -u 1000 -g 1000 -s /usr/sbin/nologin appuser && mkdir -p /app/data /home/appuser/.cache && chown -R 1000:1000 /app /home/appuser
ENV HOME=/home/appuser
USER 1000:1000

EXPOSE 8003

CMD ["context-service"]
