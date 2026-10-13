//! N9-13: monotonic, exclusive stage attribution across awaits and retries.
//! Only the last completed scalar summary may enter an existing final delta.
//! Its own fsync cannot be measured before it finishes: persist the preceding
//! completed summary at the next final save, while detail reads expose the latest
//! memory sample. Extra writes and partial totals disguised as completed totals
//! were rejected. Rings/percentiles never enter a workspace serialization.
use std::cell::RefCell;
use std::collections::{HashMap, VecDeque};
use std::future::Future;
use std::time::Instant;

use super::{RuntimeKey, WatchBotJobConfig, WatchBotManager};
use serde::{Deserialize, Serialize};

pub(super) const RING_CAPACITY: usize = 128;
const MAX_METRIC_JOBS: usize = 256;

#[derive(Clone, Copy)]
pub(crate) enum Stage {
    WorkspaceUniverse,
    QuotesPrefilter,
    AccountReconcile,
    StoreHistory,
    FormingCandles,
    IndicatorsGraph,
    DecisionRisk,
    OrderTransport,
    Persistence,
}

#[derive(Debug, Clone, Copy, Default, Serialize, Deserialize)]
pub struct Stages {
    pub workspace_universe: u64,
    pub quotes_prefilter: u64,
    pub account_reconcile: u64,
    pub store_history: u64,
    pub forming_candles: u64,
    pub indicators_graph: u64,
    pub decision_risk: u64,
    pub order_transport: u64,
    pub persistence: u64,
}
impl Stages {
    fn from_ns(ns: [u64; 9]) -> Self {
        Self {
            workspace_universe: ns[0] / 1000,
            quotes_prefilter: ns[1] / 1000,
            account_reconcile: ns[2] / 1000,
            store_history: ns[3] / 1000,
            forming_candles: ns[4] / 1000,
            indicators_graph: ns[5] / 1000,
            decision_risk: ns[6] / 1000,
            order_transport: ns[7] / 1000,
            persistence: ns[8] / 1000,
        }
    }
    pub(super) fn sum(&self) -> u64 {
        self.workspace_universe
            + self.quotes_prefilter
            + self.account_reconcile
            + self.store_history
            + self.forming_candles
            + self.indicators_graph
            + self.decision_risk
            + self.order_transport
            + self.persistence
    }
}

#[derive(Debug, Clone, Copy, Default, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Trigger {
    #[default]
    Poll,
    Manual,
    QuoteTick,
    OrderFill,
    PositionClosed,
    Other,
}
impl Trigger {
    pub(super) fn event(value: &str) -> Self {
        match value {
            "quote_tick" => Self::QuoteTick,
            "order_fill" => Self::OrderFill,
            "position_closed" => Self::PositionClosed,
            _ => Self::Other,
        }
    }
}

/// All durations are integer microseconds; rounding residue belongs to remainder.
/// No symbol codes, unbounded error strings, sample arrays or percentiles.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct CycleMetrics {
    pub logical_cycle_total: Option<u64>,
    pub evaluation_attempt_total: u64,
    pub stages: Stages,
    pub remainder: u64,
    pub attempts: u32,
    pub trigger: Trigger,
    pub dry_run: bool,
    pub success: bool,
    pub stock_count: u32,
    pub code_revision: String,
    pub interval_seconds: u64,
    pub signal_timeframe: String,
}

#[derive(Clone, Copy, Default)]
struct Point {
    ns: u64,
    stages: [u64; 9],
}
struct Recorder {
    start: Instant,
    last: Instant,
    stage: Option<Stage>,
    totals: [u64; 9],
    context: CycleMetrics,
    logical: bool,
}
impl Recorder {
    fn new(trigger: Trigger, logical: bool) -> Self {
        let now = Instant::now();
        Self {
            start: now,
            last: now,
            stage: None,
            totals: [0; 9],
            logical,
            context: CycleMetrics {
                trigger,
                code_revision: crate::calendar_contract::revision()
                    .chars()
                    .filter(char::is_ascii_alphanumeric)
                    .take(40)
                    .collect(),
                ..Default::default()
            },
        }
    }
    fn point(&mut self) -> Point {
        let now = Instant::now();
        if let Some(stage) = self.stage {
            self.totals[stage as usize] += (now - self.last).as_nanos() as u64;
        }
        self.last = now;
        Point {
            ns: (now - self.start).as_nanos() as u64,
            stages: self.totals,
        }
    }
    fn sample(&mut self, begin: Point, logical: bool, success: bool) -> CycleMetrics {
        let end = self.point();
        let total = (end.ns - begin.ns) / 1000;
        let mut sample = self.context.clone();
        sample.stages = Stages::from_ns(std::array::from_fn(|i| end.stages[i] - begin.stages[i]));
        sample.remainder = total - sample.stages.sum();
        sample.success = success;
        if logical {
            sample.logical_cycle_total = Some(total);
        } else {
            sample.logical_cycle_total = None;
            sample.evaluation_attempt_total = total;
            sample.attempts = 1;
        }
        sample
    }
}
tokio::task_local! { static RECORDER: RefCell<Recorder>; }

pub(crate) struct StageGuard(Option<Option<Stage>>);
pub(crate) fn enter(stage: Stage) -> StageGuard {
    StageGuard(
        RECORDER
            .try_with(|recorder| {
                let mut recorder = recorder.borrow_mut();
                recorder.point();
                recorder.stage.replace(stage)
            })
            .ok(),
    )
}
impl Drop for StageGuard {
    fn drop(&mut self) {
        if let Some(previous) = self.0 {
            let _ = RECORDER.try_with(|recorder| {
                let mut recorder = recorder.borrow_mut();
                recorder.point();
                recorder.stage = previous;
            });
        }
    }
}
pub(super) fn is_logical() -> bool {
    RECORDER
        .try_with(|recorder| recorder.borrow().logical)
        .unwrap_or(false)
}

pub(super) fn context(config: &WatchBotJobConfig) {
    let _ = RECORDER.try_with(|recorder| {
        let context = &mut recorder.borrow_mut().context;
        context.dry_run = config.dry_run;
        context.stock_count = config.stocks.len().min(u32::MAX as usize) as u32;
        context.interval_seconds = config.interval_seconds;
        context.signal_timeframe = config
            .signal_timeframe
            .chars()
            .filter(char::is_ascii_alphanumeric)
            .take(8)
            .collect();
    });
}

#[derive(Default)]
pub(super) struct MetricsStore {
    per_job: HashMap<RuntimeKey, JobMetrics>,
    clock: u64,
}
struct JobMetrics {
    latest: Option<CycleMetrics>,
    logical: VecDeque<CycleMetrics>,
    attempts: VecDeque<CycleMetrics>,
    touched: u64,
}
impl MetricsStore {
    fn push(&mut self, key: RuntimeKey, sample: CycleMetrics, completed_scope: bool) {
        self.clock += 1;
        if self.per_job.len() >= MAX_METRIC_JOBS && !self.per_job.contains_key(&key) {
            if let Some(oldest) = self
                .per_job
                .iter()
                .min_by_key(|(_, value)| value.touched)
                .map(|(key, _)| key.clone())
            {
                self.per_job.remove(&oldest);
            }
        }
        let job = self.per_job.entry(key).or_insert_with(|| JobMetrics {
            latest: None,
            logical: VecDeque::with_capacity(RING_CAPACITY),
            attempts: VecDeque::with_capacity(RING_CAPACITY),
            touched: 0,
        });
        job.touched = self.clock;
        if completed_scope {
            job.latest = Some(sample.clone());
        }
        let ring = if sample.logical_cycle_total.is_some() {
            &mut job.logical
        } else {
            &mut job.attempts
        };
        if ring.len() == RING_CAPACITY {
            ring.pop_front();
        }
        ring.push_back(sample);
    }
    fn latest(&self, key: &RuntimeKey) -> Option<CycleMetrics> {
        self.per_job.get(key).and_then(|job| job.latest.clone())
    }
}

impl WatchBotManager {
    pub(super) fn last_cycle_metrics(&self, key: &RuntimeKey) -> Option<CycleMetrics> {
        self.cycle_metrics
            .lock()
            .unwrap_or_else(|error| error.into_inner())
            .latest(key)
    }
    pub(super) async fn measure_logical<F: Future<Output = bool>>(&self, key: RuntimeKey, work: F) {
        #[cfg(test)]
        if std::env::var("N913_METRICS").as_deref() == Ok("off") {
            work.await;
            return;
        }
        RECORDER
            .scope(RefCell::new(Recorder::new(Trigger::Poll, true)), async {
                let success = work.await;
                let sample = RECORDER.with(|recorder| {
                    recorder
                        .borrow_mut()
                        .sample(Point::default(), true, success)
                });
                self.cycle_metrics
                    .lock()
                    .unwrap_or_else(|error| error.into_inner())
                    .push(key, sample, true);
            })
            .await;
    }
    pub(super) async fn measure_attempt<F: Future<Output = Result<(), String>>>(
        &self,
        key: RuntimeKey,
        trigger: Trigger,
        work: F,
    ) -> Result<(), String> {
        // Runtime switch exists only in the test binary for A/B; no deployment env bypass.
        #[cfg(test)]
        if std::env::var("N913_METRICS").as_deref() == Ok("off") {
            return work.await;
        }
        if RECORDER.try_with(|_| ()).is_ok() {
            self.finish_attempt(key, work).await
        } else {
            RECORDER
                .scope(
                    RefCell::new(Recorder::new(trigger, false)),
                    self.finish_attempt(key, work),
                )
                .await
        }
    }
    async fn finish_attempt<F: Future<Output = Result<(), String>>>(
        &self,
        key: RuntimeKey,
        work: F,
    ) -> Result<(), String> {
        let start = RECORDER.with(|recorder| recorder.borrow_mut().point());
        let result = work.await;
        let sample = RECORDER.with(|recorder| {
            let mut recorder = recorder.borrow_mut();
            let sample = recorder.sample(start, false, result.is_ok());
            recorder.context.evaluation_attempt_total = sample.evaluation_attempt_total;
            recorder.context.attempts += 1;
            sample
        });
        self.cycle_metrics
            .lock()
            .unwrap_or_else(|error| error.into_inner())
            .push(key, sample, !is_logical());
        result
    }
    pub(crate) fn cycle_metrics_status(&self) -> serde_json::Value {
        // Readiness must not queue behind a workspace fsync. A busy snapshot is
        // explicitly unknown for this cached response, never a false zero.
        let active_jobs = self.inner.try_lock().ok().map(|guard| {
            guard
                .workspaces
                .values()
                .flat_map(|workspace| &workspace.jobs)
                .filter(|job| job.config.enabled)
                .count()
        });
        let store = self
            .cycle_metrics
            .lock()
            .unwrap_or_else(|error| error.into_inner());
        let logical = store
            .per_job
            .values()
            .flat_map(|job| &job.logical)
            .filter_map(|sample| sample.logical_cycle_total)
            .collect();
        let attempts = store
            .per_job
            .values()
            .flat_map(|job| &job.attempts)
            .map(|sample| sample.evaluation_attempt_total)
            .collect();
        serde_json::json!({"active_jobs":active_jobs,"logical_cycle_total":distribution(logical),"evaluation_attempt_total":distribution(attempts)})
    }
}
fn distribution(mut values: Vec<u64>) -> serde_json::Value {
    values.sort_unstable();
    let percentile = |percent: usize| {
        values
            .get((values.len() * percent).div_ceil(100).saturating_sub(1))
            .copied()
    };
    serde_json::json!({"count":values.len(),"total_us":values.iter().sum::<u64>(),"p50_us":percentile(50),"p95_us":percentile(95)})
}

#[cfg(test)]
mod tests {
    use super::*;

    #[tokio::test]
    async fn n913_status_never_waits_for_workspace_persistence_lock() {
        let manager = WatchBotManager::default();
        let _saving = manager.inner.lock().await;
        let status = manager.cycle_metrics_status();
        assert_eq!(status["active_jobs"], serde_json::Value::Null);
        assert_eq!(status["logical_cycle_total"]["count"], 0);
        assert_eq!(
            status["evaluation_attempt_total"]["p95_us"],
            serde_json::Value::Null
        );
    }

    #[tokio::test]
    async fn n913_detail_reads_latest_without_mutating_durable_workspace() {
        use super::super::*;
        let manager = WatchBotManager::default();
        let mut workspace = empty_workspace("fixture", "prod", "dry-run");
        let job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({"config": {
            "id":"job", "name":"fixture", "strategy_name":"fixture", "stocks":[], "dry_run":true
        }}))
        .unwrap();
        workspace.jobs.push(job);
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key("fixture", "prod", "dry-run"), workspace);
        let key = runtime_key("fixture", "prod", "dry-run", "job");
        manager
            .measure_attempt(key.clone(), Trigger::Manual, async { Ok(()) })
            .await
            .unwrap();
        let detail = manager
            .get_job_checked("fixture", "prod", "dry-run", "job")
            .await
            .unwrap()
            .unwrap();
        assert!(detail.runtime.last_cycle_metrics.is_some());
        assert_eq!(
            serde_json::to_value(detail.runtime.last_cycle_metrics).unwrap(),
            serde_json::to_value(manager.last_cycle_metrics(&key)).unwrap()
        );
        let durable = manager
            .workspace_snapshot("fixture", "prod", "dry-run")
            .await;
        assert!(durable.jobs[0].runtime.last_cycle_metrics.is_none());
        assert!(
            serde_json::to_value(&durable).unwrap()["jobs"][0]["runtime"]
                .get("last_cycle_metrics")
                .is_none()
        );
    }

    #[tokio::test]
    async fn n913_stage_sums_include_retries_errors_and_final_save() {
        let manager = WatchBotManager::default();
        let key = super::super::runtime_key("fixture", "prod", "dry-run", "job");
        manager
            .measure_logical(key.clone(), async {
                for success in [false, true] {
                    let result = manager
                        .measure_attempt(key.clone(), Trigger::Poll, async {
                            let _outer = enter(Stage::WorkspaceUniverse);
                            {
                                let _inner = enter(Stage::StoreHistory);
                                tokio::time::sleep(std::time::Duration::from_millis(2)).await;
                            }
                            if success {
                                Ok(())
                            } else {
                                Err("fixture stale revision".into())
                            }
                        })
                        .await;
                    assert_eq!(result.is_ok(), success);
                    if !success {
                        tokio::time::sleep(std::time::Duration::from_millis(10)).await;
                    }
                }
                {
                    let _save = enter(Stage::Persistence);
                    tokio::time::sleep(std::time::Duration::from_millis(2)).await;
                }
                true
            })
            .await;
        let store = manager.cycle_metrics.lock().unwrap();
        let job = &store.per_job[&key];
        let last = job.logical.back().unwrap();
        assert_eq!(
            last.stages.sum() + last.remainder,
            last.logical_cycle_total.unwrap()
        );
        assert_eq!(last.attempts, 2);
        assert!(last.remainder >= 10_000);
        assert!(last.stages.persistence >= 2_000);
        assert!(!job.attempts[0].success);
        assert!(job.attempts[1].success);
        for attempt in &job.attempts {
            assert_eq!(
                attempt.stages.sum() + attempt.remainder,
                attempt.evaluation_attempt_total
            );
            assert!(attempt.stages.store_history >= 2_000);
        }
        assert!(
            last.logical_cycle_total.unwrap()
                > job
                    .attempts
                    .iter()
                    .map(|s| s.evaluation_attempt_total)
                    .sum()
        );
        println!("N913 exact integer-us sum error=0; retries=2, failed attempt retained, final persistence included");
    }

    #[test]
    fn n913_ring_bounds_evict_oldest_and_percentiles_are_memory_only() {
        let mut store = MetricsStore::default();
        let key = super::super::runtime_key("fixture", "prod", "dry-run", "job");
        for value in 0..RING_CAPACITY + 7 {
            store.push(
                key.clone(),
                CycleMetrics {
                    logical_cycle_total: Some(value as u64),
                    ..Default::default()
                },
                true,
            );
            store.push(
                key.clone(),
                CycleMetrics {
                    evaluation_attempt_total: value as u64,
                    ..Default::default()
                },
                false,
            );
        }
        let job = &store.per_job[&key];
        assert_eq!(job.logical.len(), RING_CAPACITY);
        assert_eq!(job.attempts.len(), RING_CAPACITY);
        assert_eq!(job.logical.front().unwrap().logical_cycle_total, Some(7));
        assert_eq!(job.attempts.front().unwrap().evaluation_attempt_total, 7);
        let json = serde_json::to_value(job.latest.as_ref().unwrap()).unwrap();
        assert!(!json.to_string().contains("p50"));
        assert!(!json
            .as_object()
            .unwrap()
            .values()
            .any(serde_json::Value::is_array));
        assert_eq!(
            distribution(vec![1, 2, 3, 4, 5, 6, 7, 8, 9, 10])["p95_us"],
            10
        );
        assert_eq!(distribution(vec![])["p50_us"], serde_json::Value::Null);
        for index in 0..MAX_METRIC_JOBS + 1 {
            store.push(
                super::super::runtime_key("fixture", "prod", "dry-run", &index.to_string()),
                CycleMetrics::default(),
                true,
            );
        }
        assert_eq!(store.per_job.len(), MAX_METRIC_JOBS);
        assert!(!store.per_job.contains_key(&key));
        let sample_bound = std::mem::size_of::<CycleMetrics>() + 40 + 8;
        println!("N913 sample_bound={sample_bound} bytes; 2 rings * {RING_CAPACITY} samples + 1 latest = {} bytes/job; jobs<={MAX_METRIC_JOBS} (keys/map overhead separate)", sample_bound*(2*RING_CAPACITY+1));
    }
}
