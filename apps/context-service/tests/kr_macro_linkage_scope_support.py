from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies

# 스코프 프로파일 노옵 목록에 없어서 실호출로 새어나갈 수 있는 시장 소스들.
# 매크로 연동 테스트는 네트워크를 타면 안 되므로 여기서 함께 막는다.
_EXTRA_MARKET_PROVIDER_NAMES = (
    "get_domestic_price_snapshot_ls",
    "get_kr_technical_indicators",
)


def patch_kr_macro_linkage_scope_dependencies(monkeypatch, *, skip: set[str]) -> None:
    patch_kr_scope_dependencies(monkeypatch, skip=skip)
    for name in _EXTRA_MARKET_PROVIDER_NAMES:
        if name in skip:
            continue
        monkeypatch.setattr(kr_provider, name, lambda *args, **kwargs: "")


def capture_us_macro_linkage_kwargs(monkeypatch, *, scope: str) -> dict[str, object]:
    """지정 스코프로 번들을 만들고 us_macro_linkage 태스크가 받은 kwargs 를 돌려준다."""
    patch_kr_macro_linkage_scope_dependencies(monkeypatch, skip={"fetch_us_kr_macro_linkage"})

    captured: dict[str, object] = {}

    def fake_us_kr_macro_linkage(*args, **kwargs):
        captured["positional"] = args
        captured.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "fetch_us_kr_macro_linkage", fake_us_kr_macro_linkage)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope=scope)
    return captured
