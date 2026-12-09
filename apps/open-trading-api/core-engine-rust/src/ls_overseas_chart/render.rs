//! Legacy chart wire assembly: rows, session counters, empty state and the
//! fields the gateway/front-end decode. No provider call and no cache here.
use super::*;
/// 봉 하나를 응답 JSON 으로. `ts`(시작)와 `ts_end`/`local_time_end`(= LS 원문 라벨)를
/// **함께** 실어, 소비자가 "이 라벨이 시작이냐 끝이냐"를 다시 추측하지 않게 한다.
/// 필드 이름은 게이트웨이 디코더(`market_overseas_chart.go`)와 짝이라 바꾸면 안 된다.
fn candle_json(c: &OverseasCandle, span_secs: Option<i64>, origin: Option<&str>) -> Value {
    let mut obj = serde_json::Map::new();
    obj.insert("ts".into(), json!(c.ts));
    obj.insert("local_date".into(), json!(c.local_date));
    obj.insert("local_time".into(), json!(c.local_time));
    obj.insert("trading_date".into(), json!(c.trading_date));
    obj.insert("session".into(), json!(c.session));
    // 분봉만 구간 끝을 갖는다. 일봉 계열은 구간이 "그 거래일"이라 시각이 없다.
    if let Some(span) = span_secs {
        if !c.local_time.is_empty() {
            let ts_end = c.ts + span;
            let (end_date, end_time) = us_session::local_yyyymmdd_hhmmss_from_epoch(ts_end);
            obj.insert("ts_end".into(), json!(ts_end));
            obj.insert("local_date_end".into(), json!(end_date));
            obj.insert("local_time_end".into(), json!(end_time));
        }
    }
    obj.insert("open".into(), json!(c.open));
    obj.insert("high".into(), json!(c.high));
    obj.insert("low".into(), json!(c.low));
    obj.insert("close".into(), json!(c.close));
    obj.insert("volume".into(), json!(c.volume));
    obj.insert("amount".into(), json!(c.amount));
    if let Some(origin) = origin {
        obj.insert("origin".into(), json!(origin));
    }
    Value::Object(obj)
}

/// 세션 필터 적용 + `limit` 절삭(최신 우선) 후 JSON 조립.
#[allow(clippy::too_many_arguments)]
pub(super) fn render(
    symbol: &str,
    exchcd: &str,
    period: &str,
    ncnt: Option<u32>,
    session_filter: Option<&'static str>,
    limit: usize,
    result: &ChartResult,
    stale: bool,
    error: Option<&str>,
) -> Value {
    render_at(
        chrono::Utc::now().timestamp(),
        symbol, exchcd, period, ncnt, session_filter, limit, result, stale, error,
    )
}

/// Clock-injected form of [`render`]. The wall clock only feeds the
/// `suspect_kst_date` flag and `now_session`; both keep identical values when
/// the caller passes the same instant.
#[allow(clippy::too_many_arguments)]
pub(super) fn render_at(
    now: i64,
    symbol: &str,
    exchcd: &str,
    period: &str,
    ncnt: Option<u32>,
    session_filter: Option<&'static str>,
    limit: usize,
    result: &ChartResult,
    stale: bool,
    error: Option<&str>,
) -> Value {
    let data = &result.fetch;
    let prov = &result.prov;
    // 세션별 개수는 **필터 전** 전체 기준으로 센다 — 프론트가 탭마다 재조회하지
    // 않고도 "이 세션엔 봉이 몇 개다"를 알 수 있어야 하고, 애프터 후반(ET 18:00~
    // 20:00)처럼 실제로 비는 구간을 가짜로 채우지 않고 정직하게 0 으로 보인다.
    let mut session_counts = serde_json::Map::new();
    for code in [
        us_session::DAYTIME,
        us_session::PREMARKET,
        us_session::REGULAR,
        us_session::AFTER,
        us_session::CLOSED,
    ] {
        let n = data
            .candles
            .iter()
            .filter(|c| c.session == Some(code))
            .count();
        session_counts.insert(code.to_string(), json!(n));
    }
    let unlabeled = data.candles.iter().filter(|c| c.session.is_none()).count();

    // Filter and limit displayed rows independently of current-bar authority.
    let view = crate::chart_view::project(&data.candles,
        |c| match session_filter {
            Some(want) => c.session == Some(want),
            None => ncnt.is_none_or(|minutes| is_us_chronological_minute_bar(c.ts, minutes)),
        }, limit);
    let matched = view.matched;
    let rows = view.rows;
    let span_secs = ncnt.map(|n| n as i64 * 60);
    let candles: Vec<Value> = rows
        .iter()
        .map(|c| {
            let mut row = candle_json(
                c,
                span_secs,
                (Some(c.ts) == prov.quote_seed_ts).then_some("quote_seed"),
            );
            if ncnt.is_some() {
                let current = Some(c.ts) == prov.current_bar_ts;
                row["finality"] = json!(if current {
                    prov.current_bar_finality.as_str()
                } else {
                    "final"
                });
                // g3203/store rows are provider-backed server authority. This
                // field is intentionally independent from finality (N9-1).
                row["capture_coverage"] = json!("complete");
            } else if !crate::history_cache::is_index_symbol(symbol) {
                // US 주식 D/W/M/Y 도 봉마다 확정 여부를 싣는다. 지수는 저장
                // 확정 계약 대상이 아니라 `finality` 를 붙이지 않는다(기존 wire 유지).
                // 확정은 행별 실제 수신 시각(`bar_observed_at`)이 저장 정산 경계
                // 이상일 때만이다. 수신 시각이 없으면 fail-closed `provisional`.
                let current = Some(c.ts) == prov.current_bar_ts;
                row["finality"] = json!(if current && !prov.current_bar_finality.is_empty() {
                    prov.current_bar_finality.as_str()
                } else {
                    match crate::history_cache::us_stock_storage_settled_at(period, c.ts) {
                        Some(settled_at) => match prov.bar_observed_at.get(&c.ts) {
                            Some(observed)
                                if *observed >= settled_at.saturating_mul(1000) =>
                            {
                                "final"
                            }
                            _ => "provisional",
                        },
                        None => "final",
                    }
                });
            }
            row
        })
        .collect();

    // 현지 일자 기준 검증: 계산된 ts 가 미래로 크게 벗어나면 `date` 가 현지가 아니라
    // 한국 일자일 수 있다(문서에 명시가 없는 미검증 항목). 추측으로 보정하지 않고
    // **플래그만 세워** 프로브가 필요하다는 사실을 응답에 남긴다.
    let suspect_kst_date = ncnt.is_some() && data.candles.iter().any(|c| c.ts > now + 3600);
    // 지금 이 순간의 미장 세션. 프론트가 "어느 탭이 라이브인지"를 다시 계산하지
    // 않게 서버가 같은 판정기로 실어 보낸다 — 세션 탭이 표시 전용으로 남지 않으려면
    // 화면이 이 값을 알아야 한다(CLAUDE.md 12).
    let now_session = us_session::at(now);

    // `empty_reason` 은 사람이 읽는 문장, `empty_kind` 는 **기계 분기용 어휘**다.
    // 국장(`store_routes::empty_series_kind`)과 **같은 표**를 쓴다 — 한쪽에만
    // 넣으면 그 순간 계약이 갈리고, 프론트가 시장마다 다른 규칙을 갖게 된다.
    //   fetch_failed  = 조회가 실패했다 → 소비자는 폴백해도 된다.
    //   window        = 요청 구간/세션에만 없다 → 전체에는 봉이 있다.
    //   not_ingested  = 우리가 아직 적재하지 않았다 → 우리 결손이지 시장 사실이 아니다.
    //   axis_empty    = 그 축을 조회했고 자료가 없다 → **폴백을 멈추고 고지한다**.
    let empty = crate::chart_view::empty_state(rows.len(), data.candles.len(),
        error.is_some() || prov.live_error.is_some(), session_filter.is_some(),
        data.genuine_empty || prov.store_rows == 0 && prov.live_rows == 0);
    let (empty_reason, empty_kind): (Value, Value) = if empty == crate::chart_view::EmptyState::Rows {
        (Value::Null, Value::Null)
    } else if let Some(err) = error {
        (json!(err), json!("fetch_failed"))
    } else if let Some(err) = prov.live_error.as_deref() {
        // 분봉은 store-miss provider가 요청 밖 봉만 돌려준 경우도 이 경로다.
        // 그 실패를 "오늘 봉"이나 시장 무자료로 좁혀 말하지 않는다.
        let label = if ncnt.is_some() {
            "분봉 LS 조회 실패"
        } else {
            "오늘 봉 LS 조회 실패"
        };
        (json!(format!("{label}: {err}")), json!("fetch_failed"))
    } else if empty == crate::chart_view::EmptyState::Window && session_filter.is_some() && !data.candles.is_empty() {
        (
            json!(format!(
                "요청 세션({})에 해당하는 봉이 없다 (전체 {}봉은 있음)",
                session_filter.unwrap_or("-"),
                data.candles.len()
            )),
            json!("window"),
        )
    } else if data.genuine_empty {
        (
            json!("LS가 이 종목/구간에 자료 없음(IGW40011 또는 0행)으로 응답"),
            json!("axis_empty"),
        )
    } else if empty == crate::chart_view::EmptyState::AxisEmpty {
        (json!("LS 응답에 봉이 없다"), json!("axis_empty"))
    } else {
        (json!("요청 구간에 남은 봉이 없다"), json!("window"))
    };

    let mut body = json!({
        "symbol": symbol,
        "exchange": exchange_label(exchcd),
        "exchcd": exchcd,
        "keysymbol": format!("{exchcd}{symbol}"),
        "period": ncnt.map(|n| format!("{n}m")).unwrap_or_else(|| period.to_string()),
        // **무엇을 근거로 그렸는가.** `store+live` = 과거는 캔들 스토어, 오늘은 LS.
        // `store` = 오늘 봉을 못 붙였다(`include_today=0` 이거나 `live_error`).
        // `live`/`ls_g3204` = 스토어에 그 구간이 없어 제한된 LS leg에서 받았다.
        "source": if prov.source.is_empty() { format!("ls_{}", data.tr) } else { prov.source.clone() },
        "store_rows": prov.store_rows,
        "live_rows": prov.live_rows,
        // **이 종목을 어디까지 팠나.** `from` 이 최고령 봉, `to` 가 최신 봉,
        // `rows` 가 이번 응답이 스토어에서 읽어 온 행수다. 스토어를 이번에 쓰지
        // 않았어도(`used:false`) 파일이 있으면 채운다 — 적재 깊이는 LS 폴백 여부와
        // 무관한 사실이고, 숨기면 얕은 적재가 폴백 뒤에 가려진다.
        // 파일 자체가 없을 때만 `null` 이다.
        "store_coverage": if prov.store_from.is_empty() {
            Value::Null
        } else {
            json!({
                "from": prov.store_from,
                "to": prov.store_to,
                "rows": prov.store_read_rows,
                // 이 커버리지가 어느 파일의 것인가. 3m 처럼 저장되지 않는 주기는
                // 1m 에서 집계되므로 요청 주기와 다를 수 있다.
                "period": prov.store_period,
                "used": prov.store_used,
                // 요청이 `days` 를 명시해 스토어 읽기에 창을 걸었는가. 거짓이면
                // 스토어가 가진 전량을 읽었다는 뜻이다.
                "window_applied": prov.store_window_applied,
                "window_from": prov.store_window_from,
                // 안 쓴 스토어의 커버리지를 같은 필드에 싣는 이상, note 도 그 사실을
                // 말해야 한다 — 안 그러면 `from`/`to` 를 이 차트의 출처로 읽는다.
                "note": if prov.store_used {
                    // 스토어는 6컬럼(ts,OHLCV)이라 거래대금을 갖고 있지 않다. 없는
                    // 값을 지어내지 않으려고 0 으로 두고 그 사실을 여기서 고지한다.
                    "스토어 행의 amount 는 0 이다(6컬럼 CSV 규약). 실제 거래대금은 LS 라이브 행에만 있다."
                } else {
                    "이번 응답은 스토어를 쓰지 않았다(커버리지 문턱 미달 또는 적재 지연). \
                     from/to 는 이 종목의 적재 깊이일 뿐 이 차트의 출처가 아니다."
                },
            })
        },
        "include_today": prov.include_today,
        // 오늘 봉만 실패했을 때의 사유. 과거 봉은 그대로 나가고 화면이 이 값을 고지한다.
        "live_error": prov.live_error.clone().map(Value::from).unwrap_or(Value::Null),
        "tr": data.tr,
        // g3204 주기구분 — D/W/M 매핑이 미검증이라 실제로 보낸 값을 노출한다.
        "gubun": data.gubun,
        "timezone": us_session::ZONE_NAME,
        "session": session_filter.unwrap_or("all"),
        // 시간표는 계약본(contracts/us-session-contract.json)에 묶인 값 그대로다.
        "session_windows": us_session::WINDOWS,
        "session_note": us_session::SESSION_WINDOW_NOTE,
        // 서버가 판정한 "지금" 세션(계약본 판정기 us_session::at).
        "now_session": now_session,
        // 봉 라벨 규약. 이 필드가 없으면 다음 사람이 또 "시작이냐 끝이냐"를 추측한다
        // — 그 추측이 정규장 종가 크로스를 애프터로 보낸 원인이었다.
        //
        // **주기별로 답한다.** 종전에는 분봉 전용 상수를 일봉 계열 응답에도 그대로
        // 실어 W/M/Y 가 `interval_start` 라고 거짓 고지했다(실측 W 첫 봉 2011-01-07
        // = 그 주의 마지막 거래일). 프론트가 안 깨진 건 일봉 계열에서 되돌림 분기가
        // 주기 초 > 0 조건에 막혀 있었기 때문일 뿐이다 — 규약이 맞아서가 아니다.
        "bar_labeling": crate::session_display_candle::bar_labeling_for(period),
        "bar_labeling_note": crate::session_display_candle::bar_labeling_note_for(period),
        "session_counts": Value::Object(session_counts),
        // 세션 라벨이 없는 봉 수. 일봉이면 전부 여기 잡히는 게 정상이다.
        "session_unlabeled": unlabeled,
        // 버킷 격자가 세션 경계를 나누는가. 봉이 [시작, 시작+주기) 를 덮으므로
        // 경계가 격자선 위에 있으면 어떤 봉도 두 세션에 걸치지 않는다
        // (1·3·5·15·30·60분은 참, 4·7·45분은 거짓). 종전의 `ncnt == 1` 은 거짓
        // 주장이었다 — 1분봉도 끝 라벨 때문에 경계마다 한 봉씩 어긋나 있었다.
        "session_exact": ncnt.map(us_session::session_grid_exact).unwrap_or(false),
        "session_exact_basis": us_session::SESSION_EXACT_BASIS,
        // LS OutBlock 헤더 — 미장 세션 시간표 TR 이 없는 대신 그 종목·그 날의
        // 장 운영 구간이 여기 실려 온다(조기폐장 감지 등의 부분 대체재).
        "market_open_local": data.market_open_local,
        "market_close_local": data.market_close_local,
        // 헤더가 우리 주간거래 시작(ET 20:00)을 확인해 주는지. 추측이 아니라 LS 가
        // 준 값에서 왔다는 걸 응답이 스스로 말하게 한다(요구 3).
        "daytime_window_source": daytime_window_source(&data.market_open_local),
        // LS 애프터 공급 종료 고지. 우리 표의 애프터는 ET 20:00 까지인데 LS 는
        // `e_time`(실측 180000)에서 끊는다 — 화면이 이걸 말하지 않으면 사용자가
        // 18:00~20:00 공백을 결측으로 읽는다.
        "market_hours_note": market_hours_note(&data.market_open_local, &data.market_close_local),
        "timediff": data.timediff,
        "ls_pages": data.pages,
        // 페이지 상한에 걸려 더 남았을 수 있다 — "전부"라고 말하지 않게 한다.
        // **스토어 히트 경로에서는 항상 거짓이다**: 디스크 읽기에는 LS 페이지가
        // 개입하지 않으므로 캡이 스토어를 자를 수 없다(요구 1).
        "truncated": data.truncated,
        // 왜 잘렸는가. 빈 문자열이면 안 잘렸다는 뜻이다.
        "truncated_reason": prov.truncated_reason,
        "stale": stale,
        "error": error.map(Value::from).unwrap_or(Value::Null),
        "local_date_basis": if suspect_kst_date { "suspect_kst" } else { "local" },
        "count": candles.len(),
        "total_count": view.total,
        // 적용된 봉 수 상한과, 그것 때문에 실제로 잘렸는지. 요청 `limit` 이 가진
        // 것보다 크면 `limit_truncated` 는 거짓이고 `count == matched` 다.
        "limit": limit,
        "limit_truncated": matched > limit,
        "empty_reason": empty_reason,
        "candles": candles,
    });
    // `json!` 매크로 재귀 한도를 넘기지 않으려고 마지막 키는 조립 뒤에 꽂는다
    // (이 응답은 이미 40키가 넘는다). 계약상 위치는 `empty_reason` 옆이다.
    body["empty_kind"] = empty_kind;
    body["current_bar_state"] = json!(prov.current_bar_state);
    body["current_bar_ts"] = json!(prov.current_bar_ts);
    body["expected_bucket"] = json!(prov.expected_bucket);
    body["state_as_of"] = json!(prov.state_as_of);
    body["retry_at"] = json!(prov.retry_at);
    body["current_bar_source"] = json!(prov.current_bar_source);
    body["trading_date"] = json!(prov.trading_date);
    body["expected_source_axis"] = json!(prov.expected_source_axis);
    body["live_leg_outcome"] = json!(prov.live_leg_outcome);
    body["live_leg_rows"] = json!(prov.live_leg_rows);
    body["skipped_reason"] = json!(prov.skipped_reason);
    body["provider_error_class"] = json!(prov.provider_error_class);
    body["provider_error_message"] = json!(prov.provider_error_message);
    body["current_bar_finality"] = json!(prov.current_bar_finality);
    body["provider_finality"] = json!(prov.provider_finality);
    body["provider_captured_at"] = if prov.provider_captured_at.is_empty() {
        Value::Null
    } else {
        json!(prov.provider_captured_at)
    };
    body["quote_seed_outcome"] = if prov.quote_seed_outcome.is_empty() {
        Value::Null
    } else {
        json!(prov.quote_seed_outcome)
    };
    body["period_seed"] = crate::provider_finality::period_seed_scope(period);
    body["current_bar_capture_coverage"] = if ncnt.is_some() && prov.current_bar_ts.is_some() {
        json!("complete")
    } else {
        Value::Null
    };
    crate::intraday_adapter::us_chart(&mut body, prov.intraday.as_ref());
    let timeframe = body
        .get("period")
        .and_then(Value::as_str)
        .unwrap_or(period)
        .to_string();
    crate::persistence_coverage::us_history(&mut body, symbol, &timeframe);
    body
}

pub(super) fn attach_observations(mut body: Value, symbol: &str, stale: bool, prov: &Provenance) -> Value {
    if stale {
        return body;
    }
    if let Some((minutes, acquisition)) = &prov.api_observation {
        let windows: Vec<crate::us_session_authority::DeskSessionWindow> = body["desk_chart"]
            ["windows"]
            .as_array()
            .map(|windows| {
                windows
                    .iter()
                    .filter_map(|w| {
                        Some(crate::us_session_authority::DeskSessionWindow {
                            trading_date: w["trading_date"].as_str()?.into(),
                            session: w["session"].as_str()?.into(),
                            session_start_ts: w["session_start_ts"].as_i64()?,
                            end_ts: w["end_ts"].as_i64()?,
                            calendar_generation: w["calendar_generation"].as_str()?.into(),
                            slot_generation: w["slot_generation"].as_str()?.into(),
                        })
                    })
                    .collect()
            })
            .unwrap_or_default();
        body["chart_observation"] = crate::us_chart_observation::minute_metadata_for_period(
            symbol, *minutes, &windows, acquisition,
        );
        body["desk_chart"]["api_observation"] = body["chart_observation"].clone();
    }
    if let Some(desk) = body.get_mut("desk_chart").and_then(Value::as_object_mut) {
        if let Some((minutes, fetch)) = &prov.native_bucket_observation {
            if let Some(observation) = crate::us_chart_observation::native_bucket_metadata(*minutes, fetch) {
                desk.insert("native_bucket_observation".into(), observation);
            }
        }
    }
    body
}

/// 주간거래 창의 출처를 응답이 스스로 밝히게 한다.
///
/// 우리 표의 `daytime` 시작은 ET 20:00 이고, LS `g3203OutBlock.s_time` 이 같은
/// `200000` 을 준다(실측 2026-08-07 AAPL/NAS). 두 값이 같으면 "LS 헤더가 확인해 준
/// 값", 다르거나 비어 있으면 "계약본 표 단독"이라고 말한다 — 조용히 같은 값인 척
/// 하지 않는다.
pub(super) fn daytime_window_source(market_open_local: &str) -> Value {
    let s_time = market_open_local.trim();
    let confirmed = s_time == us_session::DAYTIME_START_LOCAL;
    json!({
        "start_local": us_session::DAYTIME_START_LOCAL,
        "basis": if confirmed { "ls_g3203_s_time" } else { "contract_table_only" },
        "ls_s_time": s_time,
        "confirmed_by_ls_header": confirmed,
        // 브로커 주문 창은 세션 표와 다른 축이다. 실측 2026-08-06~07 AAPL:
        // LS ET 20:03~03:21 / KIS BAQ ET 21:00~03:54 — KIS 가 한 시간 좁다.
        "note": "주간거래 봉은 ET 20:00(=LS s_time)부터다. KIS 주간거래(BAQ/BAY/BAA) \
                 주문 접수는 KST 10:00(≈ET 21:00 EDT / 22:00 EST) 개시라 앞 한 시간은 \
                 조회만 되고 주문은 안 된다 — 그건 브로커 주문 창이지 시장 경계가 \
                 아니라서 세션 표에 넣지 않는다(실측 2026-08-06~07 AAPL: LS ET \
                 20:03~03:21 / KIS BAQ ET 21:00~03:54).",
    })
}

/// LS 헤더의 장 운영 구간을 화면이 그대로 읽을 문장으로. 값이 비면 빈 문자열이다
/// (없는 사실을 지어내지 않는다).
pub(super) fn market_hours_note(market_open_local: &str, market_close_local: &str) -> String {
    let open = market_open_local.trim();
    let close = market_close_local.trim();
    if open.is_empty() && close.is_empty() {
        return String::new();
    }
    let fmt = |v: &str| -> String {
        if v.len() == 6 {
            format!("{}:{}", &v[0..2], &v[2..4])
        } else {
            v.to_string()
        }
    };
    // 실측(2026-08-07 AAPL): s_time=200000, e_time=180000. 종료가 시작보다 이르므로
    // 한 거래일이 자정을 넘긴다는 뜻이다 — 그 사실을 문장이 직접 말하게 한다.
    let overnight = open.len() == 6 && close.len() == 6 && close < open;
    // Screen text: the window only. A header is one observation, not a
    // provider-wide absence policy, so no verdict about empty slots is added.
    format!(
        "장 운영(ET) {}~{}{}",
        if open.is_empty() {
            "-".to_string()
        } else {
            fmt(open)
        },
        if close.is_empty() {
            "-".to_string()
        } else {
            fmt(close)
        },
        if overnight { "(익일)" } else { "" }
    )
}
