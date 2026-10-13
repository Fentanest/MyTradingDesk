from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_toss_test_support import patch_toss_capture


def test_build_kr_bundle_skips_company_query_lookup(monkeypatch):
    """번들은 Toss 게시물을 받되 회사명 조회는 하지 않는다.

    회사명 해석은 yfinance ``.info`` 호출(실측 0.4~1.2초)인데 Toss 는 이 값을
    표시용 토픽 라벨로만 쓴다(subject id 는 티커에서 만든다). 수집과 라벨 조회를
    한 플래그로 묶어두면 둘 중 하나를 포기해야 한다.
    """

    def should_not_run(_ticker):
        raise AssertionError("bundle Toss path should not resolve company query eagerly")

    captured_kwargs = patch_toss_capture(monkeypatch, resolve_company_query=should_not_run)

    bundle = kr_provider.build_kr_bundle("005930", "2026-05-23", scope="bundle")

    assert bundle["status"] in {"ok", "partial", "empty"}
    # 라벨은 포기하지만 수집 자체는 켜져 있어야 한다.
    assert captured_kwargs["defer_comment_feed"] is False
    assert captured_kwargs["defer_metadata_lookup"] is False
