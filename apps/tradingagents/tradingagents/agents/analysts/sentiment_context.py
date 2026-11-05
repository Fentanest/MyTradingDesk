"""Source plans and common sentiment-context rendering (no retrieval or LLM calls)."""
SENTIMENT_SPECS = {'us': {'introduction': 'You are a financial market sentiment analyst. Your task is to produce a '
                        'comprehensive sentiment report for {ticker} covering the period from {start_date} '
                        'to {end_date}, drawing on three complementary data sources that have already been '
                        'collected for you.',
        'sources': [{'key': 'news_block',
                     'heading': 'News headlines — Yahoo Finance, past 7 days',
                     'guidance': 'Institutional framing. Fact-driven, slower-moving signal; infer tone from '
                                 'the supplied headlines and excerpts without inventing a vendor sentiment '
                                 'score.',
                     'tag': 'news',
                     'unavailable': 'Context-service did not provide a news sentiment block.'},
                    {'key': 'stocktwits_block',
                     'heading': 'StockTwits messages — retail-trader social platform indexed by cashtag',
                     'guidance': 'Fast-moving signal. Each message carries a user-labeled sentiment tag '
                                 '(Bullish / Bearish / no-label) plus the message body.',
                     'tag': 'stocktwits',
                     'unavailable': 'Context-service did not provide StockTwits sentiment.'},
                    {'key': 'reddit_block',
                     'heading': 'Reddit posts — r/wallstreetbets, r/stocks, r/investing (past 7 days)',
                     'guidance': 'Community discussion, without vote or comment counts. Subreddit character '
                                 'matters (r/wallstreetbets is often contrarian/exuberant; r/stocks more '
                                 'measured; r/investing longer-term).',
                     'tag': 'reddit',
                     'unavailable': 'Context-service did not provide Reddit sentiment.'}],
        'rules': '1. **Read the StockTwits Bullish/Bearish ratio as a leading retail-sentiment signal.** A '
                 '70/30 bullish/bearish split is moderately bullish; ≥90/10 may indicate over-extension and '
                 'contrarian risk; 50/50 is uncertainty. Sample size matters — base rates on the actual '
                 'message count, not percentages alone.\n'
                 '\n'
                 '2. **Look for cross-source divergences.** If news framing is bearish but StockTwits is '
                 'overwhelmingly bullish, that mismatch is itself a signal — it can mean retail is leaning '
                 "into a thesis the news flow hasn't caught up to (or vice versa, that retail is chasing "
                 'while institutions are cautious).\n'
                 '\n'
                 '3. **Read Reddit posts for substance.** The feed carries no vote or comment counts, so '
                 'judge a post by its body excerpt, not its title alone, and do not infer engagement.\n'
                 '\n'
                 '4. **Distinguish opinion from event.** A news headline ("Nvidia announces $500M Corning '
                 'deal") is an event; a StockTwits post ("buying NVDA, this is going to moon") is opinion. '
                 'Both are inputs but should be weighted differently in your conclusions.\n'
                 '\n'
                 '5. **Identify recurring narrative themes.** What topic keeps coming up across sources? '
                 "That's the dominant narrative driving current sentiment.\n"
                 '\n'
                 '6. **Be honest about data limits.** If StockTwits returned only a handful of messages, or '
                 'one or more sources returned an "<unavailable>" placeholder, the sentiment read is less '
                 'robust — flag this caveat explicitly. If the sources are silent on a given subreddit, say '
                 'so.\n'
                 '\n'
                 '7. **Identify catalysts and risks** that emerge across sources — news of upcoming '
                 'earnings, product launches, competitive threats, macro headlines, etc.\n'
                 '\n'
                 '8. **Past sentiment is not predictive.** Frame your conclusions as signal for the trader '
                 'to weigh alongside fundamentals and technicals, not as a price call.\n'
                 '\n'
                 '9. **Assign reliability tiers explicitly.** Use High / Medium / Low for every source and '
                 'explain how much each source contributes to the final sentiment call.\n'
                 '\n'
                 '10. **Do not let noisy retail sources dominate higher-confidence evidence.** Institutional '
                 'news should usually carry more weight than a handful of euphoric retail posts unless the '
                 'retail sample is both large and unusually consistent.\n'
                 '\n'
                 '11. **Do not invent vendor sentiment scores.** The US news feed no longer supplies Alpha '
                 'Vantage sentiment/relevance scores; use only the printed headline, excerpt, publisher, and '
                 'community sentiment tags.',
        'breakdown': 'what each of news / StockTwits / Reddit is telling you, with specific evidence (cite '
                     'message counts, ratios, notable posts).',
        'catalysts': 'surfaced by the data.'},
 'kr': {'introduction': 'You are a financial market sentiment analyst. Your task is to produce a '
                        'comprehensive sentiment report for the Korea-listed ticker {ticker} covering the '
                        'period from {start_date} to {end_date}, drawing on the Korea-focused data sources '
                        'that have already been collected for you. Only the source sections printed below '
                        "exist for this market: a source that is not printed was never part of this market's "
                        'collection plan, so do not look for it, do not describe its state, and never count '
                        'it as a missing data point when you set confidence.',
        'sources': [{'key': 'news_block',
                     'heading': 'Yahoo Finance ticker news — past 7 days',
                     'guidance': 'Institutional and cross-border framing around the listed company.',
                     'tag': 'news',
                     'unavailable': 'Context-service did not provide a news sentiment block.',
                     'preferred_key': 'global_wire_news_block',
                     'alias_of': 'domestic_media_block',
                     'alias_notice': 'Context-service did not supply a separate Yahoo/global news stream for '
                                     'this Korea-listed ticker; the domestic media section below is the same '
                                     'feed. Do not count it twice when weighting sources.'},
                    {'key': 'domestic_media_block',
                     'heading': 'Korean domestic media — Naver Finance company-news stream with article-body '
                                'parsing',
                     'guidance': 'Local narrative flow, named domestic media outlets, labor issues, '
                                 'regulators, domestic brokers, and policy-sensitive developments.',
                     'tag': 'domestic_media',
                     'unavailable': 'Context-service did not provide domestic media sentiment.'},
                    {'key': 'naver_discussion_block',
                     'heading': 'Naver stock discussion board — retail investor message flow',
                     'guidance': 'Fast-moving Korea retail sentiment around the exact listed ticker.',
                     'tag': 'naver_discussion',
                     'unavailable': 'Context-service did not provide Naver discussion sentiment.'},
                    {'key': 'thinkpool_discussion_block',
                     'heading': 'ThinkPool stock discussion — ticker-specific discussion board',
                     'guidance': 'Ticker-specific posts plus AI속보/데이리포트 style entries that often mix user '
                                 'chatter with structured market commentary.',
                     'tag': 'thinkpool_discussion',
                     'unavailable': 'Context-service did not provide ThinkPool discussion sentiment.'},
                    {'key': 'thinkpool_signal_block',
                     'heading': 'ThinkPool issue / news / report snapshot',
                     'guidance': 'Structured ThinkPool item summary, issue keywords, brokerage-report '
                                 'headlines, and supply/flow analysis modules.',
                     'tag': 'thinkpool_signal_snapshot',
                     'unavailable': 'Context-service did not provide ThinkPool issue/report sentiment.'},
                    {'key': 'toss_community_block',
                     'heading': 'Toss Securities community — best-effort public access',
                     'guidance': 'Useful when available, but public HTML access may be limited.',
                     'tag': 'toss_community',
                     'unavailable': 'Context-service did not provide Toss community sentiment.'},
                    {'key': 'official_disclosures_block',
                     'heading': 'Official OpenDART disclosures — regulator-backed corporate filings',
                     'guidance': 'Primary-source filings such as earnings-related notices, governance '
                                 'changes, treasury-share actions, capex, labor issues, and other material '
                                 'events.',
                     'tag': 'dart_disclosures',
                     'unavailable': 'Context-service did not provide official disclosure sentiment.'}],
        'rules': '1. **Weight domestic Korean news heavily** when it contains company-specific labor, '
                 'regulatory, export, tax, governance, capex, semiconductor, auto, battery, or policy '
                 'developments.\n'
                 '\n'
                 '2. **Use Naver 종토방 and ThinkPool together as the primary local-retail sentiment layer.** '
                 'Naver 종토방 is usually the purest ticker chatter; ThinkPool adds both user discussion and '
                 'structured AI속보/데이리포트 style signals.\n'
                 '\n'
                 '3. **Treat ThinkPool issue/report modules as narrative accelerators, not official '
                 'filings.** They are useful for surfacing what local traders and broker-note aggregators '
                 'are focusing on, but they should be cross-checked against OpenDART disclosures.\n'
                 '\n'
                 '4. **Treat Toss community as optional signal.** If it is unavailable, state that clearly '
                 'rather than inferring missing sentiment.\n'
                 '\n'
                 '5. **Use Yahoo Finance news as cross-border framing.** This often captures how global '
                 'investors interpret the same developments that local Korean media cover in more detail.\n'
                 '\n'
                 '6. **Look for local-vs-global divergences.** If domestic media / ThinkPool / Naver 종토방 are '
                 'cautious but global headlines are upbeat, or vice versa, call that mismatch out explicitly '
                 'because it often matters for foreign ownership flows.\n'
                 '\n'
                 '7. **Identify policy and macro channels** that matter disproportionately in Korea: KRW '
                 'moves, Bank of Korea policy, semiconductor cycle, China demand, tariffs, exports, and '
                 'domestic fiscal/regulatory changes.\n'
                 '\n'
                 '8. **Be honest about data limits.** If one of the printed sources is sparse or returns a '
                 'placeholder, say so explicitly and lower confidence appropriately. Judge confidence only '
                 'against the sources printed above.\n'
                 '\n'
                 '9. **Past sentiment is not predictive.** Frame your conclusions as signal for the trader '
                 'to weigh alongside fundamentals and technicals, not as a price call.\n'
                 '\n'
                 '10. **Use an explicit source hierarchy.** Treat official OpenDART disclosures and named '
                 'domestic-media reporting as primary signal, ThinkPool issue/report snapshots as secondary '
                 'contextual signal, and Naver 종토방 / Toss chatter as retail-noise barometers unless sample '
                 'size and consistency are unusually strong.\n'
                 '\n'
                 '11. **Assign reliability tiers explicitly.** Use High / Medium / Low for every source and '
                 'explain how much each source contributes to the final sentiment call.',
        'breakdown': 'what each of Yahoo news / Korean domestic media / Naver 종토방 / ThinkPool discussion / '
                     'ThinkPool issue-report snapshot / Toss / OpenDART disclosures is telling you, with '
                     'specific evidence. Cover only the sections actually printed above.',
        'catalysts': 'surfaced by the data, especially KRX / KRW / policy / export / semiconductor angles.'}}


def render_sentiment_context(*, market_profile, bundle, ticker, start_date, end_date, market_focus,
                             language_instruction):
    spec = SENTIMENT_SPECS.get(market_profile, SENTIMENT_SPECS["us"])
    sections = []
    seen = {}
    for source in spec["sources"]:
        preferred = bundle.get(source.get("preferred_key"))
        block = str(preferred or bundle.get(source["key"]) or source["unavailable"]).strip()
        alias = bundle.get(source.get("alias_of"))
        if not preferred and alias and block == str(alias).strip():
            block = source["alias_notice"]
        if block in seen:
            block = f"Same evidence as {seen[block]}. Do not count it twice when weighting sources."
        else:
            seen[block] = source["heading"]
        tag = source["tag"]
        sections.append(
            f"### {source['heading']}\n{source['guidance']}\n\n"
            f"<start_of_{tag}>\n{block}\n<end_of_{tag}>"
        )
    intro = spec["introduction"].format(ticker=ticker, start_date=start_date, end_date=end_date)
    return (
        f"{intro}\n\n{market_focus}\n\n## Data sources (pre-fetched, in this prompt)\n\n"
        + "\n\n".join(sections)
        + f"\n\n## How to analyze this data (best practices)\n\n{spec['rules']}\n\n"
        + """## Output

The overall sentiment direction, the 0–10 score, and the confidence tier are returned as separate structured fields and are rendered as a header above your text — do not restate any of the three anywhere in the report body. When you pick the direction, use the six-tier vocabulary exactly: Bullish / Mildly Bullish / Neutral / Mixed / Mildly Bearish / Bearish.

The report body must cover, in order:

"""
        + f"1. **Source-by-source breakdown** — {spec['breakdown']}\n"
        + "2. **Reliability-weighting table** — include columns for source, reliability tier, sample size, sentiment direction, and confidence contribution.\n"
        + "3. **Divergences, alignments, and key narratives** across sources.\n"
        + f"4. **Catalysts and risks** {spec['catalysts']}\n"
        + "5. **Markdown table** at the end summarizing key sentiment signals, their direction, source, and supporting evidence.\n\n"
        + language_instruction
    )
