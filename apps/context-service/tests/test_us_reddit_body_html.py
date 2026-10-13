"""`_strip_html` turns Reddit's embedded Atom HTML into prompt-ready text.

Guarded on its own because the RSS parsing test only checks that a phrase
survives, which a no-op implementation would also satisfy — the raw HTML
contains the same phrase. These are equality assertions so any regression in
marker extraction, tag stripping, unescaping, or whitespace collapsing fails.
"""

from __future__ import annotations

from service.providers.adapters.us_reddit import _strip_html


def test_selftext_is_extracted_between_the_sc_markers():
    content = (
        '<!-- SC_OFF --><div class="md"><p>Great <b>quarter</b> for the '
        "datacenter unit.</p></div><!-- SC_ON -->"
    )

    assert _strip_html(content) == "Great quarter for the datacenter unit."


def test_html_entities_are_unescaped():
    content = '<!-- SC_OFF --><div class="md"><p>Margins &amp; guidance &gt; consensus</p></div><!-- SC_ON -->'

    assert _strip_html(content) == "Margins & guidance > consensus"


def test_tags_are_stripped_without_the_sc_markers():
    assert _strip_html("<p>Plain <i>body</i></p>") == "Plain body"


def test_whitespace_is_collapsed_across_newlines():
    content = "<p>first line</p>\n\n   <p>second    line</p>"

    assert _strip_html(content) == "first line second line"


def test_empty_content_is_empty_string():
    assert _strip_html("") == ""
