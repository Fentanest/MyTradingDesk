//! N15-R3-5 (F-6, F-2 carry-over): the provider-D F producer for the regular
//! and after sessions. Its only output is the R2 display envelope, exactly like
//! the own-feed producer (`us_forming_bar`): no Candle/Row, no storage API and
//! no conversion to a persistable object belong in this module.
//!
//! Both sessions reuse the existing regular-basis unsettled provider D path of
//! the chart route (the LS daily TR row, or the separately sourced regular
//! quote seed). The after session is only the DISPLAY session: the price basis
//! stays `official_regular` and the value is never renamed an after-hours
//! cumulative. A quote seed keeps its own kind and its real capture time and
//! is never presented as a provider TR row. No-row and error outcomes of both
//! legs are reported as authority states (reason tokens), never guessed.
//!
//! The input is a typed observation of the rendered base D response (the
//! transport parses it); nothing here reads the store, the clock or a broker.
use crate::session_display_candle::{
    DisplayBarKind, DisplayIdentity, DisplayOhlcv, DisplayPeriod, SessionDisplayCandle,
};
use crate::us_forming_session::{FormingSession, SessionCode};
use anyhow::{Context, Result};

/// Price basis of every provider-D F: the official regular session, also
/// while the after session is displayed.
pub(crate) const PRICE_BASIS: &str = "official_regular";

/// The rendered base D's current row (the provider row or the seed row).
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct ProviderDailyRow {
    pub ts: i64,
    pub trading_date: Option<String>,
    pub ohlcv: [f64; 5],
    pub origin: Option<String>,
}

/// Authority facts the base D already reports. Empty strings are "not
/// reported" (legacy base) and never read as success.
#[derive(Clone, Debug, Default, PartialEq)]
pub(crate) struct ProviderDailyObservation {
    /// `present` | `seeded` | `missing_retryable` | `not_expected` | ``.
    pub current_state: String,
    /// `forming` (regular) | `provisional` (after) | `final` | ``. Reported
    /// as-is; it never changes the price basis.
    pub current_finality: String,
    /// Outcome of the base's provider daily leg: `bars` | `no_row` | `error`
    /// | `skipped` | ``.
    pub daily_leg: String,
    /// Outcome of the regular quote seed: `applied` | `no_row` | `error` |
    /// `not_applicable` | ``.
    pub quote_seed: String,
    /// Acquisition time of the provider row or of the seed (epoch seconds).
    pub captured_at: Option<i64>,
    /// When the base determined its current-bar authority (epoch seconds).
    pub state_as_of: Option<i64>,
    pub current_row: Option<ProviderDailyRow>,
}

/// Regular/after provider D as the display envelope. Err = no valid identity
/// (the transport then discards any previous F). Every eligible identity gets a
/// terminal `forming` or `unavailable` result with an authority reason.
pub(crate) fn produce(
    session: &FormingSession,
    observation: &ProviderDailyObservation,
) -> Result<SessionDisplayCandle> {
    let identity = &session.identity;
    let session_code = match identity.session_code {
        SessionCode::Regular => "regular",
        SessionCode::After => "after",
        _ => anyhow::bail!("not_provider_session"),
    };
    let window = session.session_window.context("inactive_authority")?;
    let display_time = session.display_time.context("missing_display_label")?;
    let row = observation.current_row.as_ref();
    let seeded = observation.current_state == "seeded"
        || row.is_some_and(|row| row.origin.as_deref() == Some("quote_seed"));
    let mut output = SessionDisplayCandle {
        identity: DisplayIdentity {
            schema: u32::from(identity.schema),
            symbol: identity.symbol.clone(),
            period: DisplayPeriod::D,
            trading_date: identity
                .trading_date
                .context("missing_trading_date")?
                .to_string(),
            session_code: session_code.into(),
            session_start_ts: identity.session_start_ts.context("missing_session_start")?,
            authority_generation: identity
                .authority_generation
                .clone()
                .context("missing_authority_generation")?,
        },
        forming_bar: None,
        bar_kind: if seeded {
            DisplayBarKind::QuoteSeed
        } else {
            DisplayBarKind::ProviderUnsettled
        },
        state: "unavailable".into(),
        reason: None,
        price_basis: PRICE_BASIS.into(),
        window_start: window.window_start,
        window_end: window.window_end,
        // Minute counts and N16 evidence do not apply to a provider D.
        observed_one_minute_count: 0,
        verified_no_trade_count: 0,
        required_prefix_count: 0,
        evidence_generation: String::new(),
        // The provider never reports its trade-through time.
        data_as_of: None,
        // When this authority state was observed (the base's determination
        // time), never a trade time. A value keeps its own capture time below.
        observed_at: observation.state_as_of.unwrap_or(session.as_of),
        valid_until: session.valid_until,
        retry_at: Some(session.valid_until),
    };
    if !matches!(observation.current_state.as_str(), "present" | "seeded") {
        output.reason = Some(missing_reason(observation));
        return Ok(output);
    }
    let Some(row) = row else {
        output.reason = Some("provider_current_bar_missing".into());
        return Ok(output);
    };
    if row.trading_date.as_deref() != Some(output.identity.trading_date.as_str()) {
        output.reason = Some("provider_daily_trading_date_mismatch".into());
        return Ok(output);
    }
    if row.ts != display_time {
        output.reason = Some("display_label_mismatch".into());
        return Ok(output);
    }
    if !row.ohlcv.iter().all(|value| value.is_finite()) {
        output.reason = Some("provider_value_invalid".into());
        return Ok(output);
    }
    // A shown value carries its real acquisition time; without one it is not
    // shown (the observation time of the state is not the value's time).
    let Some(captured_at) = observation.captured_at else {
        output.reason = Some("provider_captured_at_unreported".into());
        return Ok(output);
    };
    let [open, high, low, close, volume] = row.ohlcv;
    output.forming_bar = Some(DisplayOhlcv {
        time: row.ts,
        open,
        high,
        low,
        close,
        volume,
    });
    output.state = "forming".into();
    output.reason = Some(
        if seeded {
            "quote_seed_provisional"
        } else {
            "provider_unsettled"
        }
        .into(),
    );
    output.observed_at = captured_at;
    Ok(output)
}

/// Authority state of a missing current row. The provider leg's own failure
/// is reported first; a seed error is reported when it was the only fallback
/// left. A legacy base without leg outcomes keeps its current-bar state token.
fn missing_reason(observation: &ProviderDailyObservation) -> String {
    match (
        observation.daily_leg.as_str(),
        observation.quote_seed.as_str(),
    ) {
        ("error", _) => "provider_error".into(),
        ("no_row" | "bars", "error") => "quote_seed_error".into(),
        ("no_row" | "bars", _) => "provider_no_row".into(),
        _ => format!(
            "provider_current_bar_{}",
            if observation.current_state.is_empty() {
                "unreported"
            } else {
                observation.current_state.as_str()
            }
        ),
    }
}

#[cfg(test)]
mod tests;
