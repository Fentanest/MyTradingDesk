from __future__ import annotations


DEFAULT_HEADERS = {
    "User-Agent": (
        "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 "
        "(KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36"
    )
}

NAVER_DISCUSSION_API_URL = "https://stock.naver.com/api/community/discussion/posts"
NAVER_BOARD_URL = "https://finance.naver.com/item/board.naver"
NAVER_BOARD_READ_URL = "https://finance.naver.com/item/board_read.naver"
NAVER_BOARD_DETAIL_URL = "https://m.stock.naver.com/pc/domestic/stock/{code}/discussion/{nid}"
NAVER_DISCUSSION_DETAIL_URL = "https://stock.naver.com/domestic/stock/{code}/discussion/{nid}"
NAVER_FINANCE_NEWS_IFRAME_URL = "https://finance.naver.com/item/news_news.naver"
NAVER_MOBILE_NEWS_URL = "https://n.news.naver.com/mnews/article/{office_id}/{article_id}"

THINKPOOL_ANALYSIS_SUMMARY_URL = "https://api.thinkpool.com/item/analysis/summary"
THINKPOOL_ANALYSIS_UPJONG_URL = "https://api.thinkpool.com/item/analysis/upjong"
THINKPOOL_ISSUE_KEYWORD_URL = "https://api.thinkpool.com/item/issue/keywordList"
THINKPOOL_ANALYSIS_MODULE_URL = "https://api.thinkpool.com/item/analysis/module"
THINKPOOL_DISCUSSION_LIST_URL = "https://m.thinkpool.com/bbs/itemanal/list/stock_bbs.do"
THINKPOOL_DISCUSSION_DETAIL_URL = "https://m.thinkpool.com/stockDiscuss/{code}/cont/{sn}"

DC_GALLERY_LIST_URL = "https://gall.dcinside.com/board/lists/?id=neostock"
DC_KRSTOCK_SEARCH_URL = "https://gall.dcinside.com/mgallery/board/lists/"
FMKOREA_STOCK_BOARD_URL = "https://www.fmkorea.com/stock"
CLIEN_STOCK_BOARD_URL = "https://www.clien.net/service/board/cm_stock"

MOFE_PRESS_RSS_URLS = (
    "https://www.mofe.go.kr/com/detailRssTagService.do?bbsId=MOSFBBS_000000000028",
    "https://mofe.go.kr/com/detailRssTagService.do?bbsId=MOSFBBS_000000000028",
)
MOTIE_PRESS_RSS_URLS = (
    "https://www.motie.go.kr/kor/article/ATCL3f49a5a8c/rss",
    "http://www.motie.go.kr/kor/article/ATCL3f49a5a8c/rss",
)
BOK_POLICY_PAGE_URL = "https://www.bok.or.kr/portal/singl/crncyPolicyDrcMtg/listYear.do?mtgSe=A&menuNo=200755"
BOK_ECOS_BASE_URL = "https://ecos.bok.or.kr/api"
BOK_ECOS_API_KEY_ENV = "BOK_ECOS_API_KEY"
