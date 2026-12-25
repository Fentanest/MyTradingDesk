//! Calendar wire DTOs shared with the WTS gateway artifact. The common DTOs
//! live in `crate::calendar_types`; `CalendarProof` is specialized to the
//! import evidence payload for this repository.
pub use crate::calendar_types::CalendarState;

pub type CalendarProof = crate::calendar_types::CalendarProof<crate::wts_calendar::import::Evidence>;
pub type MarketCalendarEntry =
    crate::calendar_types::MarketCalendarEntry<crate::wts_calendar::import::Evidence>;
