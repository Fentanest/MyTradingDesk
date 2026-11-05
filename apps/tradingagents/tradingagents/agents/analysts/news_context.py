"""News collection plans and regional instructions; rendering never retrieves data."""
from tradingagents.agents.utils.agent_utils import render_context_sections


NEWS_CONTEXT_SPECS = {'kr': {'sources': [{'key': 'news_block',
                     'heading': 'Pre-fetched domestic media snapshot',
                     'unavailable': 'Context-service did not provide a domestic media snapshot.',
                     'preferred_key': 'domestic_media_block'},
                    {'key': 'global_wire_news_block',
                     'heading': "Pre-fetched global wire snapshot (English wires: Reuters / WSJ / Barron's "
                                '…)',
                     'unavailable': 'Context-service did not provide a global wire snapshot.'},
                    {'key': 'thinkpool_signal_block',
                     'heading': 'Pre-fetched ThinkPool issue/report snapshot',
                     'unavailable': 'Context-service did not provide a ThinkPool issue/report snapshot.'},
                    {'key': 'policy_feed_block',
                     'heading': 'Pre-fetched official Korean policy feed snapshot',
                     'unavailable': 'Context-service did not provide a Korean policy feed snapshot.'},
                    {'key': 'insider_activity_block',
                     'heading': 'Pre-fetched normalized insider/shareholding activity',
                     'unavailable': 'Context-service did not provide an insider/shareholding snapshot.'},
                    {'key': 'official_disclosures_block',
                     'heading': 'Pre-fetched official disclosure snapshot',
                     'unavailable': 'Context-service did not provide an official disclosure snapshot.'},
                    {'key': 'us_macro_linkage_block',
                     'heading': 'Pre-fetched US→KR macro linkage snapshot (date-aligned series plus '
                                'code-computed correlation / beta / sensitivity)',
                     'unavailable': 'Context-service did not provide a US→KR macro linkage snapshot.'}],
        'guidance': ' When the instrument is Korea-listed, also consult domestic Korean media, ThinkPool '
                    'issue/report snapshots, official BOK/MOFE/MOTIE policy feeds, normalized Korean '
                    'insider/shareholding activity, and official OpenDART disclosures for company-specific '
                    'events, governance, capital allocation, and regulatory filings. Korea does not price US '
                    'macro independently, so also read the pre-computed US→KR macro linkage snapshot and '
                    'infer, from its date-aligned history and its code-computed statistics, how the current '
                    'US macro regime is likely to propagate into Korean equities and the won.',
        'regional_rule': '3. For Korea-listed names, explicitly check whether KRW, BOK policy, exports, '
                         'semiconductor cycle, China demand, tariffs, or domestic regulation are directly '
                         'relevant to this ticker.\n',
        'macro_rules': '7. The US→KR macro linkage snapshot is not a news summary: it is a date-aligned '
                       'series plus statistics computed in code. Read the numbers as given and never '
                       're-estimate them by eye. Know exactly what it does and does not carry: correlation '
                       'and beta exist ONLY for the daily pairs printed in the sensitivity table (KOSPI / '
                       'KOSDAQ / USDKRW / Korea Treasury Bond yields against 10y Treasury, dollar index, '
                       'VIX, and USDKRW). The policy rate, CPI, core PCE, and the 2s10s curve appear only as '
                       'levels or window changes for context and carry no correlation or beta — do not ask '
                       'the block for one. The block carries no foreign-flow, program-trade, or '
                       'investor-type data at all. Rate betas are quoted per +1.00%p (=100bp) of the driver, '
                       'which is not a move that happens in one session: before quoting one, rescale it to a '
                       'realistic daily move (a 10bp day is one tenth of the printed beta) and say which '
                       'move you rescaled to. Quoting the raw per-100bp figure as if it were a daily impact '
                       'overstates it roughly tenfold.\n'
                       '8. Reason historically from what the block actually prints. It gives, per pair, the '
                       'latest rolling-window correlation and beta, the min–max range those rolling values '
                       'took across the window, and the full-window values. Place the latest reading inside '
                       'that historical range — high end, low end, or middle — and say what that implies for '
                       'how strongly the channel is transmitting right now versus its own history. Then read '
                       'the window-change summary to characterise the direction of the current US regime, '
                       'and project the likely transmission into the current setup under "Country / macro '
                       'catalysts". Cite the specific rows, correlations, or betas you relied on. Do not '
                       'claim a named historical episode or a regime split that the block does not print.\n'
                       '9. Before applying any macro transmission to this name, judge whether the ticker is '
                       'genuinely exposed to the channel in question (rates, dollar / DXY, volatility, '
                       'USDKRW). Exporters and semiconductor, auto, shipbuilding, and battery names are '
                       'typically FX- and dollar-sensitive; domestic-demand, utility, telecom, and regulated '
                       'names are far less so. If the ticker is not exposed to a channel, say so and drop it '
                       'rather than pushing an index-level number onto the stock.\n'
                       '10. Respect the statistical limits of the block: correlation is not causation, a '
                       'beta is a historical average rather than a forecast, and a small sample size (low n) '
                       'or a short rolling window means low confidence — say so explicitly and widen the '
                       'range you quote. Never invent a correlation, beta, sensitivity, or lag value that '
                       'the block does not print.\n'
                       '11. If the US→KR macro linkage snapshot is a placeholder or reports that its data '
                       'was unavailable, skip the macro-transmission inference entirely and note the gap '
                       'instead of substituting a generic "US rates up, Korea down" narrative.\n'
                       '12. The domestic media snapshot and the global wire snapshot cover the same company '
                       'for different audiences and routinely frame the same event in opposite directions — '
                       'Korean outlets lead with the headline number ("사상 최대 실적"), English wires lead with '
                       'the number versus consensus ("misses forecasts"). Read both and treat any divergence '
                       'as a first-class signal rather than a contradiction to resolve: state which side '
                       'mentioned consensus, guidance, or a miss, and note that foreign institutional flow '
                       'and the ADR generally trade off the wire framing. Where the two agree, say so — that '
                       'raises confidence. If either snapshot is a placeholder, say which one is missing '
                       'instead of generalising from the one you have.\n'},
 'us': {'sources': [{'key': 'news_block',
                     'heading': 'Pre-fetched company news snapshot',
                     'unavailable': 'Context-service did not provide a company news snapshot.'},
                    {'key': 'global_news_block',
                     'heading': 'Pre-fetched global news snapshot',
                     'unavailable': 'Context-service did not provide a global news snapshot.'},
                    {'key': 'official_disclosures_block',
                     'heading': 'Pre-fetched official disclosure snapshot',
                     'unavailable': 'Context-service did not provide an official disclosure snapshot.'},
                    {'key': 'us_macro_regime_block',
                     'heading': 'Pre-fetched US macro regime (FRED)',
                     'unavailable': 'Context-service did not provide a US macro-regime snapshot.'}],
        'guidance': ' For US-listed names, read the FRED macro-regime block as measured economic context, '
                    'not as company news.',
        'regional_rule': '3. Check which country-specific macro channels are directly relevant to this ticker.\n',
        'macro_rules': ''}}

COMMON_NEWS_SOURCES = [{'key': 'prediction_markets_block',
  'heading': 'Pre-fetched Fed prediction-market scenarios (Kalshi / Polymarket)',
  'unavailable': 'Context-service did not provide a prediction-market snapshot.'},
 {'key': 'rate_expectations_block',
  'heading': 'Pre-fetched Fed Funds futures term structure',
  'unavailable': 'Context-service did not provide a Fed Funds futures curve.'},
 {'key': 'company_catalysts',
  'heading': 'Context-service direct ticker catalyst summary',
  'unavailable': 'No direct ticker catalyst summary was supplied.'},
 {'key': 'sector_catalysts',
  'heading': 'Context-service sector catalyst summary',
  'unavailable': 'No sector catalyst summary was supplied.'},
 {'key': 'macro_catalysts',
  'heading': 'Context-service macro catalyst summary',
  'unavailable': 'No macro catalyst summary was supplied.'},
 {'key': 'broad_risks',
  'heading': 'Context-service broad market risk summary',
  'unavailable': 'No broad market risk summary was supplied.'}]


def render_news_context(*, bundle, sources):
    """Print only planned sources in order, resolving aliases before deduplication."""
    sections = []
    seen = {}
    for source in sources:
        block = bundle.get(source.get("preferred_key")) or bundle.get(source["key"])
        block = str(block or source["unavailable"]).strip()
        if not block:
            continue
        # Catalyst summaries can be whole-source joins, including ## headings.
        # Remove only exact blocks bounded by the bundle's blank-line separator.
        remaining = f"\n\n{block}\n\n"
        aliases = []
        for prior, heading in seen.items():
            boundary = f"\n\n{prior}\n\n"
            if boundary in remaining:
                remaining = remaining.replace(boundary, "\n\n")
                aliases.append(heading)
        body = remaining.strip()
        if aliases:
            body += "\nSame evidence as: " + "; ".join(aliases) + ". Do not count it twice."
        seen.setdefault(block, source["heading"])
        sections.append((source["heading"], body))
    return render_context_sections(sections, min_dedupe_chars=1)
