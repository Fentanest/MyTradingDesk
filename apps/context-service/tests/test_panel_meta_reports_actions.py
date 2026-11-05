from service.providers.panel_meta_reports import extract_report_entries


def test_recommendation_counts_and_earnings_are_not_broker_actions():
    entries = extract_report_entries([
        {"title": "추천 추이", "items": ["period=2026-11-01 | buy=12 | hold=5"]},
        {"title": "최근 실적 서프라이즈", "items": ["period=2026-09-30 | actual=1.85 | estimate=1.77"]},
    ])
    assert all(entry["action_entries"] == [] for entry in entries)


def test_yfinance_combined_grade_fields_keep_the_actual_change():
    entry = extract_report_entries([{
        "title": "Recent broker actions",
        "items": ["2026-11-04 00:00:00: Example Research | action=up | from=Hold -> to=Buy"],
    }])[0]
    assert entry["action_entries"] == [{
        "published_at": "2026-11-04 00:00:00", "broker": "Example Research",
        "action": "up", "from_grade": "Hold", "to_grade": "Buy", "link": "", "link_label": "",
    }]
