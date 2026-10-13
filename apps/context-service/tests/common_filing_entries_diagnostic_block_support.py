from __future__ import annotations


def build_common_filing_diagnostic_blocks() -> list[dict[str, object]]:
    return [
        {
            "title": "Headings discovered",
            "items": ["분기보고서", "목 차"],
            "paragraphs": [],
        },
        {
            "title": "Body excerpts",
            "items": ["핵심 사업 내용"],
            "paragraphs": ["핵심 본문 요약"],
        },
        {
            "title": "Prioritized note paragraphs",
            "items": ["주석 핵심 1"],
            "paragraphs": ["주석 핵심 2"],
        },
        {
            "title": "Section coverage map",
            "items": ["4. 매출 및 수주상황"],
            "paragraphs": [],
        },
    ]
