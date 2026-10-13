from __future__ import annotations

import json


def build_naver_discussion_api_payload() -> dict[str, object]:
    return {
        "offset": "-9223372036854775807",
        "pageSize": 5,
        "posts": [
            {
                "id": "420662497",
                "discussionType": "domesticStock",
                "itemCode": "005930",
                "itemName": "삼성전자",
                "writer": {"nickname": "댓글만은양심에맡기자"},
                "writtenAt": "2026-05-21T15:33:01",
                "title": "정용진 도라이 회장",
                "contentJsonSwReplaced": json.dumps(
                    {
                        "document": {
                            "components": [
                                {
                                    "value": [
                                        {
                                            "value": [
                                                {
                                                    "value": "예전부터 연예인병 관종",
                                                }
                                            ]
                                        }
                                    ]
                                }
                            ]
                        }
                    },
                    ensure_ascii=False,
                ),
            },
            {
                "id": "420662555",
                "discussionType": "domesticStock",
                "itemCode": "005930",
                "itemName": "삼성전자",
                "writer": {"nickname": "삼전주주"},
                "writtenAt": "2026-05-21T15:33:22",
                "title": "30만원 뚫자",
                "contentSwReplacedButImg": "종가 30만원 가자",
            },
            {
                "id": "420662600",
                "discussionType": "domesticStock",
                "itemCode": "000660",
                "itemName": "SK하이닉스",
                "writer": {"nickname": "다른종목"},
                "writtenAt": "2026-05-21T15:34:00",
                "title": "하이닉스 글",
                "contentSwReplacedButImg": "다른 종목 글",
            },
        ],
        "lastOffset": "-420662555",
    }


def build_empty_naver_discussion_api_payload() -> dict[str, object]:
    return {"offset": "-9223372036854775807", "pageSize": 10, "posts": [], "lastOffset": ""}
