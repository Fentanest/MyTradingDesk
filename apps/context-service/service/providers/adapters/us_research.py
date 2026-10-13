"""미장 리서치 호환 모듈.

브로커 추천·실적 서프라이즈는 Finnhub 어댑터가 담당한다. 무료로 얻을 수 없던
Alpha Vantage 실적 콜 전문 함수는 제거했다.
"""

from .us_finnhub import get_finnhub_broker_reports as get_broker_reports

__all__ = ["get_broker_reports"]
