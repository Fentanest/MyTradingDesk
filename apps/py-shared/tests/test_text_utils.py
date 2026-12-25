from __future__ import annotations

from mtd_shared.text_utils import strip_html


def test_extracts_selftext_between_sc_markers() -> None:
    content = (
        '<!-- SC_OFF --><div class="md"><p>Great <b>quarter</b> for the '
        "datacenter unit.</p></div><!-- SC_ON -->"
    )
    assert strip_html(content) == "Great quarter for the datacenter unit."


def test_strips_tags_and_collapses_whitespace() -> None:
    assert strip_html("<p>Plain <i>body</i></p>") == "Plain body"
    assert strip_html("<p>first line</p>\n\n   <p>second    line</p>") == (
        "first line second line"
    )


def test_unescapes_html_entities() -> None:
    content = (
        '<!-- SC_OFF --><div class="md"><p>Margins &amp; guidance &gt; '
        "consensus</p></div><!-- SC_ON -->"
    )
    assert strip_html(content) == "Margins & guidance > consensus"


def test_empty_content_is_empty_string() -> None:
    assert strip_html("") == ""
