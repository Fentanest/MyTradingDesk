FROM python:3.14-slim AS builder

ENV PYTHONDONTWRITEBYTECODE=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1

RUN python -m venv /opt/venv
ENV PATH="/opt/venv/bin:$PATH"

WORKDIR /build
COPY apps/py-shared /build/apps/py-shared
COPY apps/tradingagents /build/apps/tradingagents
COPY apps/context-service /build/apps/context-service
RUN pip install --no-cache-dir /build/apps/py-shared /build/apps/tradingagents /build/apps/context-service

FROM python:3.14-slim

ARG VCS_REF="unversioned"
LABEL org.opencontainers.image.revision="${VCS_REF}"

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PORT=8003

COPY --from=builder /opt/venv /opt/venv
ENV PATH="/opt/venv/bin:$PATH"

WORKDIR /app
EXPOSE 8003

CMD ["context-service"]
