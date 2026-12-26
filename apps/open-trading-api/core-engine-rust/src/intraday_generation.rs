//! N16 content bindings. Only typed descriptors are encoded; raw wire additions
//! are never canonicalized. Sorting candle/page arrays or numeric revisions was
//! rejected: only the U11 source-member lists have set-like ordering.

#[allow(unused_imports)]
pub use crate::intraday_generation_core::{encode, hash, response, rows};
