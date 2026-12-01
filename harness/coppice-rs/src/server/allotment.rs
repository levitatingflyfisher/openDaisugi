//! The allotment verbs: the lease ledger for shared GPUs and memory
//! (ADR-0031, ADR-0034, ADR-0035).
//!
//! The core ledger is one pure step function (`step`), ported from
//! `clients/go/allotment/`, and this module is also its server driver,
//! ported from `harness/coppice/internal/server/allotment.go` and
//! `scopejoin.go`.
//!
//! The driver never loads, unloads or prompts a model. A holder frees the
//! card. The arbiter of a data dir is the server that holds its start lock.
//! A refusal of the ledger is part of an ok reply; protocol error codes are
//! reserved for requests the server cannot read.

use std::collections::{BTreeMap, HashSet};
use std::fs::{self, OpenOptions};
use std::io::{BufRead, BufReader, Read, Write};
use std::net::{TcpStream, ToSocketAddrs};
use std::os::unix::fs::{DirBuilderExt, OpenOptionsExt};
use std::os::unix::process::CommandExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::sync::{mpsc, Arc, Condvar, Mutex};
use std::thread;
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde_json::value::RawValue;
use serde_json::{json, Value};

use super::{Client, Server};
use crate::gojson;
use crate::proto::{self, Request, Response};
use crate::sys;
use crate::web::localca::rfc3339_nano;

/// The ledger file in the data dir.
const ALLOT_LEDGER_FILE: &str = "allotment-ledger.json";
/// Where Linux reports available RAM.
const MEMINFO_PATH: &str = "/proc/meminfo";
/// Snapshot format version.
const SNAPSHOT_VERSION: i64 = 1;

const ALLOT_TICK_EVERY: Duration = Duration::from_secs(5);
const ALLOT_SAVE_EVERY: Duration = Duration::from_secs(5);
const ALLOT_POLICY_EVERY: Duration = Duration::from_secs(5 * 60);
const ALLOT_OBSERVE_TIMEOUT: Duration = Duration::from_millis(500);
const ALLOT_OBSERVE_EVERY: Duration = Duration::from_secs(2);
const ALLOT_CONFIG_TIMEOUT: Duration = Duration::from_secs(3);
const READ_CAP: u64 = 1 << 20;

const NS_PER_SEC: i128 = 1_000_000_000;

/// Refusal codes.
const CODE_BAD_CLAIM: &str = "bad_claim";
const CODE_NO_SUCH_CARD: &str = "no_such_card";
const CODE_NOT_OFFERED: &str = "not_offered";
const CODE_LOW_RAM: &str = "low_ram";
const CODE_LEASE_LOST: &str = "lease_lost";
const CODE_NOT_ARBITER: &str = "not_arbiter";

/// Yield modes.
const YIELD_INTERRUPTIBLE: &str = "interruptible";
const YIELD_HOLD: &str = "hold";
const YIELD_SERVE: &str = "serve";

/// Resident sources.
const SOURCE_OBSERVED: &str = "observed";
const SOURCE_REPORTED: &str = "reported";

/// Preemption / hold / RAM yield rules.
const RULE_PREEMPT: &str = "preempt";
const RULE_HOLD: &str = "hold";
const RULE_LOW_RAM: &str = "low_ram";
const YIELD_LOG_KEEP: usize = 50;

/// Next release reasons.
const WHY_YIELD: &str = "yield";
const WHY_DECLARED: &str = "declared";
const WHY_MAX_HOLD: &str = "max_hold";

/// Memory card constants.
const RAM_CARD: &str = "ram";
const BACKEND_RAM: &str = "ram";
const RAM_NOT_KNOWN: i64 = -1;

/// Fair-share / scheduling constants.
const WAIT_POLL_S: i64 = 2;
const BUCKET_STEP: f64 = 0.25;
const MIN_SWITCH_COST_S: f64 = 1.0;
const MAX_SWITCH_COST_S: f64 = 600.0;

/// Run book constants (ADR-0035).
const FALLBACK_GRANT_MB: i64 = 5 * 1024;
const RUN_BOOK_PER_KIND: usize = 20;
const RUN_BOOK_AGE_NS: i128 = 30 * 24 * 3600 * NS_PER_SEC;
const RUN_GRANT_NATURAL: i64 = 3;
const RUN_GRANT_MIN_MB: i64 = 512;
const RUN_GRANT_STEP_MB: i64 = 256;
const RUN_KIND_MAX: usize = 64;

const END_SELF: &str = "self";
const END_CAP: &str = "cap";
const END_SIGNAL: &str = "signal";

/// Owner kinds.
const KIND_PANE: &str = "pane";
const KIND_PLUGIN: &str = "plugin";
const KIND_LOCAL: &str = "local";
const KIND_TOKEN: &str = "token";

/// UTC timestamp in nanoseconds since the Unix epoch.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
struct Ts(i128);

impl Ts {
    fn now() -> Ts {
        let d = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default();
        Ts(d.as_secs() as i128 * NS_PER_SEC + d.subsec_nanos() as i128)
    }

    fn unix_secs(self) -> i64 {
        self.0.div_euclid(NS_PER_SEC) as i64
    }

    fn add_ns(self, ns: i128) -> Ts {
        Ts(self.0 + ns)
    }

    fn add_secs(self, secs: i64) -> Ts {
        Ts(self.0 + secs as i128 * NS_PER_SEC)
    }

    fn sub_ns(self, other: Ts) -> i128 {
        self.0 - other.0
    }

    fn sub_secs_f64(self, other: Ts) -> f64 {
        (self.0 - other.0) as f64 / 1e9
    }

    fn to_rfc3339(self) -> String {
        let secs = self.0.div_euclid(NS_PER_SEC) as i64;
        let nanos = self.0.rem_euclid(NS_PER_SEC) as u32;
        rfc3339_nano(secs, nanos)
    }
}

fn dur_seconds(ns: i128) -> i64 {
    (ns / NS_PER_SEC) as i64
}

fn days_from_civil(y: i64, m: i64, d: i64) -> i64 {
    let y = y - if m <= 2 { 1 } else { 0 };
    let era = if y >= 0 { y } else { y - 399 } / 400;
    let yoe = y - era * 400;
    let doy = (153 * (m + if m > 2 { -3 } else { 9 }) + 2) / 5 + d - 1;
    let doe = yoe * 365 + yoe / 4 - yoe / 100 + doy;
    era * 146_097 + doe - 719_468
}

fn is_leap(y: i64) -> bool {
    (y % 4 == 0 && y % 100 != 0) || (y % 400 == 0)
}

/// Parses an RFC3339 / RFC3339Nano timestamp. Go's zero time
/// ("0001-01-01T00:00:00Z") returns Ok(None).
fn parse_rfc3339(s: &str) -> Result<Option<Ts>, String> {
    let b = s.as_bytes();
    if b.len() < 20 {
        return Err(format!("parsing time {} as RFC3339", sys::go_quote(s)));
    }
    let dig = |from: usize, to: usize| -> Result<i64, String> {
        let slice = s.get(from..to).ok_or_else(|| "bad time".to_string())?;
        if !slice.bytes().all(|c| c.is_ascii_digit()) {
            return Err("bad time".to_string());
        }
        slice.parse::<i64>().map_err(|_| "bad time".to_string())
    };
    if b[4] != b'-'
        || b[7] != b'-'
        || (b[10] != b'T' && b[10] != b't')
        || b[13] != b':'
        || b[16] != b':'
    {
        return Err(format!("parsing time {} as RFC3339", sys::go_quote(s)));
    }
    let year = dig(0, 4)?;
    let month = dig(5, 7)?;
    let day = dig(8, 10)?;
    let hour = dig(11, 13)?;
    let min = dig(14, 16)?;
    let sec = dig(17, 19)?;
    let max_day = match month {
        1 | 3 | 5 | 7 | 8 | 10 | 12 => 31,
        4 | 6 | 9 | 11 => 30,
        2 => {
            if is_leap(year) {
                29
            } else {
                28
            }
        }
        _ => return Err(format!("parsing time {} as RFC3339", sys::go_quote(s))),
    };
    if !(1..=max_day).contains(&day) || hour > 23 || min > 59 || sec > 59 {
        return Err(format!("parsing time {} as RFC3339", sys::go_quote(s)));
    }
    let mut pos = 19;
    let mut nanos: i128 = 0;
    if pos < b.len() && b[pos] == b'.' {
        pos += 1;
        let start = pos;
        while pos < b.len() && b[pos].is_ascii_digit() {
            pos += 1;
        }
        if pos == start {
            return Err(format!("parsing time {} as RFC3339", sys::go_quote(s)));
        }
        let frac = &s[start..pos];
        let mut mul: i128 = 100_000_000;
        for ch in frac.bytes().take(9) {
            nanos += (ch - b'0') as i128 * mul;
            mul /= 10;
        }
    }
    let tz_secs: i64 = match b.get(pos) {
        Some(b'Z') | Some(b'z') if pos + 1 == b.len() => 0,
        Some(sign @ (b'+' | b'-')) if pos + 6 == b.len() && b[pos + 3] == b':' => {
            let th = dig(pos + 1, pos + 3)?;
            let tm = dig(pos + 4, pos + 6)?;
            if th > 23 || tm > 59 {
                return Err(format!("parsing time {} as RFC3339", sys::go_quote(s)));
            }
            let off = th * 3600 + tm * 60;
            if *sign == b'-' {
                -off
            } else {
                off
            }
        }
        _ => return Err(format!("parsing time {} as RFC3339", sys::go_quote(s))),
    };
    if year == 1
        && month == 1
        && day == 1
        && hour == 0
        && min == 0
        && sec == 0
        && nanos == 0
        && tz_secs == 0
    {
        return Ok(None);
    }
    let days = days_from_civil(year, month, day);
    let secs = days * 86_400 + hour * 3600 + min * 60 + sec - tz_secs;
    Ok(Some(Ts(secs as i128 * NS_PER_SEC + nanos)))
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, PartialOrd, Ord)]
enum Band {
    #[default]
    Unset = 0,
    Idle = 1,
    Scavenger = 2,
    Lead = 3,
    Interactive = 4,
}

impl Band {
    fn parse(s: &str) -> Result<Band, String> {
        match s {
            "idle" => Ok(Band::Idle),
            "scavenger" => Ok(Band::Scavenger),
            "lead" => Ok(Band::Lead),
            "interactive" => Ok(Band::Interactive),
            _ => Err(format!(
                "{} is not a band. The bands are interactive, lead, scavenger and idle",
                sys::go_quote(s)
            )),
        }
    }

    fn as_str(self) -> &'static str {
        match self {
            Band::Idle => "idle",
            Band::Scavenger => "scavenger",
            Band::Lead => "lead",
            Band::Interactive => "interactive",
            Band::Unset => "unset",
        }
    }

    fn may_preempt(self, victim: Band) -> bool {
        self != Band::Unset && victim != Band::Unset && self > victim
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, PartialOrd, Ord)]
enum Reach {
    #[default]
    Unset = 0,
    Device = 1,
    House = 2,
    Rented = 3,
    Cloud = 4,
}

impl Reach {
    fn parse(s: &str) -> Result<Reach, String> {
        match s {
            "device" => Ok(Reach::Device),
            "house" => Ok(Reach::House),
            "rented" => Ok(Reach::Rented),
            "cloud" => Ok(Reach::Cloud),
            _ => Err(format!(
                "{} is not a reach. The reaches are device, house, rented and cloud",
                sys::go_quote(s)
            )),
        }
    }

    fn or_default(self) -> Reach {
        if self == Reach::Unset {
            Reach::House
        } else {
            self
        }
    }

    fn as_str(self) -> &'static str {
        match self {
            Reach::Device => "device",
            Reach::House => "house",
            Reach::Rented => "rented",
            Reach::Cloud => "cloud",
            Reach::Unset => "",
        }
    }
}

fn owner_kind(o: &str) -> &'static str {
    if o == KIND_LOCAL {
        return KIND_LOCAL;
    }
    if let Some((kind, id)) = o.split_once(':') {
        if !id.is_empty() {
            match kind {
                KIND_PANE => return KIND_PANE,
                KIND_PLUGIN => return KIND_PLUGIN,
                KIND_LOCAL => return KIND_LOCAL,
                KIND_TOKEN => return KIND_TOKEN,
                _ => {}
            }
        }
    }
    ""
}

fn owner_valid(o: &str) -> bool {
    !owner_kind(o).is_empty()
}

fn owner_remote(o: &str) -> bool {
    owner_kind(o) == KIND_TOKEN
}

fn owner_key_valid(key: &str) -> bool {
    matches!(key, KIND_PANE | KIND_PLUGIN | KIND_LOCAL | KIND_TOKEN) || owner_valid(key)
}

#[derive(Clone, Debug, Default)]
struct OwnerRule {
    share: f64,
    ceiling: Band,
    has_ceiling: bool,
    #[allow(dead_code)]
    reach: Reach,
}

#[derive(Clone, Debug)]
struct Policy {
    ttl_ns: i128,
    notice_ns: i128,
    grace_lead_ns: i128,
    grace_scavenger_ns: i128,
    grace_idle_ns: i128,
    min_run_ns: i128,
    age_full_ns: i128,
    usage_half_life_ns: i128,
    switch_cost_ns: i128,
    max_hold_ns: i128,
    max_declared_hold_ns: i128,
    scavenger_floor_ns: i128,
    scavenger_floor_window_ns: i128,
    weight_fairshare: f64,
    weight_age: f64,
    offered: bool,
    remote_ceiling: Band,
    min_ram_free_mb: i64,
    place: Reach,
    #[allow(dead_code)]
    ram_budget_mb: i64,
    ram_reserve_mb: i64,
    owners: BTreeMap<String, OwnerRule>,
}

impl Default for Policy {
    fn default() -> Self {
        Policy {
            ttl_ns: 60 * NS_PER_SEC,
            notice_ns: 5 * NS_PER_SEC,
            grace_lead_ns: 60 * NS_PER_SEC,
            grace_scavenger_ns: 30 * NS_PER_SEC,
            grace_idle_ns: 30 * NS_PER_SEC,
            min_run_ns: 30 * NS_PER_SEC,
            age_full_ns: 600 * NS_PER_SEC,
            usage_half_life_ns: 4 * 3600 * NS_PER_SEC,
            switch_cost_ns: 60 * NS_PER_SEC,
            max_hold_ns: 30 * 60 * NS_PER_SEC,
            max_declared_hold_ns: 2 * 3600 * NS_PER_SEC,
            scavenger_floor_ns: 2 * 3600 * NS_PER_SEC,
            scavenger_floor_window_ns: 10 * 60 * NS_PER_SEC,
            weight_fairshare: 1.0,
            weight_age: 1.0,
            offered: true,
            place: Reach::House,
            remote_ceiling: Band::Scavenger,
            min_ram_free_mb: 4096,
            ram_budget_mb: 0,
            ram_reserve_mb: 6000,
            owners: BTreeMap::new(),
        }
    }
}

impl Policy {
    fn grace_ns(&self, b: Band) -> i128 {
        match b {
            Band::Scavenger => self.grace_scavenger_ns,
            Band::Idle => self.grace_idle_ns,
            _ => self.grace_lead_ns,
        }
    }

    fn renew_every_ns(&self, b: Band) -> i128 {
        let d = if b == Band::Scavenger || b == Band::Idle {
            self.notice_ns
        } else {
            self.ttl_ns / 3
        };
        d.max(NS_PER_SEC)
    }

    fn wait_every_ns(&self, b: Band) -> i128 {
        let mut d = self.renew_every_ns(b);
        if b == Band::Interactive || b == Band::Lead {
            d = d.min(WAIT_POLL_S as i128 * NS_PER_SEC);
        }
        d.max(NS_PER_SEC)
    }

    fn rule(&self, o: &str) -> (f64, Band) {
        let mut share = 1.0;
        let mut ceiling = Band::Lead;
        let mut share_set = false;
        let mut ceiling_set = false;
        for key in [o, owner_kind(o)] {
            if let Some(r) = self.owners.get(key) {
                if !share_set && r.share > 0.0 {
                    share = r.share;
                    share_set = true;
                }
                if !ceiling_set && r.has_ceiling {
                    ceiling = r.ceiling;
                    ceiling_set = true;
                }
            }
        }
        if owner_remote(o) && ceiling > self.remote_ceiling {
            ceiling = self.remote_ceiling;
        }
        (share, ceiling)
    }
}

#[derive(Clone, Debug, Default)]
struct Card {
    host: String,
    gpu: String,
    endpoint: String,
    backend: String,
    vram_total_mb: i64,
    models: Option<Vec<String>>,
}

impl Card {
    fn is_ram(&self) -> bool {
        self.backend == BACKEND_RAM
    }

    fn to_value(&self) -> Value {
        let models = match &self.models {
            Some(v) => Value::Array(v.iter().map(|s| json!(s)).collect()),
            None => Value::Null,
        };
        gojson::obj(vec![
            ("host", json!(self.host)),
            ("gpu", json!(self.gpu)),
            ("endpoint", json!(self.endpoint)),
            ("backend", json!(self.backend)),
            ("vram_total_mb", json!(self.vram_total_mb)),
            ("models", models),
        ])
    }
}

#[derive(Clone, Debug, Default, PartialEq, Eq)]
struct Loaded {
    model: String,
    vram_mb: i64,
}

impl Loaded {
    fn to_value(&self) -> Value {
        gojson::obj(vec![
            ("model", json!(self.model)),
            ("vram_mb", json!(self.vram_mb)),
        ])
    }
}

fn sort_loaded(models: &mut [Loaded]) {
    models.sort_by(|a, b| a.model.cmp(&b.model));
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum LeaseState {
    Held,
    Yielding,
}

impl LeaseState {
    fn as_str(self) -> &'static str {
        match self {
            LeaseState::Held => "held",
            LeaseState::Yielding => "yielding",
        }
    }

    fn parse(s: &str) -> Result<LeaseState, String> {
        match s {
            "held" => Ok(LeaseState::Held),
            "yielding" => Ok(LeaseState::Yielding),
            _ => Err(format!("invalid lease state {}", sys::go_quote(s))),
        }
    }
}

#[derive(Clone, Debug)]
struct Lease {
    token: u64,
    epoch: u64,
    host: String,
    gpu: String,
    owner: String,
    holder: String,
    band: Band,
    share: f64,
    due_at: Option<Ts>,
    estimate_s: i64,
    yield_mode: String,
    serves: String,
    acquired_at: Ts,
    expires_at: Ts,
    model: String,
    vram_mb: i64,
    state: LeaseState,
    yield_by: Option<Ts>,
    cooperative: bool,
    floor_until: Option<Ts>,
    scope: String,
    backfill: bool,
}

impl Lease {
    fn push_fields(&self, out: &mut Vec<(&'static str, Value)>) {
        out.push(("token", json!(self.token)));
        out.push(("epoch", json!(self.epoch)));
        out.push(("host", json!(self.host)));
        out.push(("gpu", json!(self.gpu)));
        out.push(("owner", json!(self.owner)));
        out.push(("holder", json!(self.holder)));
        out.push(("band", json!(self.band.as_str())));
        out.push(("share", gojson::float(self.share)));
        if let Some(t) = self.due_at {
            out.push(("due_at", json!(t.to_rfc3339())));
        }
        if self.estimate_s != 0 {
            out.push(("estimate_s", json!(self.estimate_s)));
        }
        out.push(("yield", json!(self.yield_mode)));
        if !self.serves.is_empty() {
            out.push(("serves", json!(self.serves)));
        }
        out.push(("acquired_at", json!(self.acquired_at.to_rfc3339())));
        out.push(("expires_at", json!(self.expires_at.to_rfc3339())));
        out.push(("model", json!(self.model)));
        out.push(("vram_mb", json!(self.vram_mb)));
        out.push(("state", json!(self.state.as_str())));
        if let Some(t) = self.yield_by {
            out.push(("yield_by", json!(t.to_rfc3339())));
        }
        if self.cooperative {
            out.push(("cooperative", json!(true)));
        }
        if let Some(t) = self.floor_until {
            out.push(("floor_until", json!(t.to_rfc3339())));
        }
        if !self.scope.is_empty() {
            out.push(("scope", json!(self.scope)));
        }
        if self.backfill {
            out.push(("backfill", json!(true)));
        }
    }

    fn to_value(&self) -> Value {
        let mut fields = Vec::with_capacity(22);
        self.push_fields(&mut fields);
        gojson::obj(fields)
    }

    fn to_reply_value(&self, policy: &Policy, now: Ts) -> Value {
        let mut fields = Vec::with_capacity(25);
        self.push_fields(&mut fields);
        let remaining_s = dur_seconds(self.expires_at.sub_ns(now)).max(0);
        let renew_in_s = dur_seconds(policy.renew_every_ns(self.band));
        fields.push(("remaining_s", json!(remaining_s)));
        fields.push(("renew_in_s", json!(renew_in_s)));
        if self.state == LeaseState::Yielding {
            let left = self
                .yield_by
                .map(|y| dur_seconds(y.sub_ns(now)).max(0))
                .unwrap_or(0);
            fields.push(("yield_in_s", json!(left)));
        }
        gojson::obj(fields)
    }

    fn to_status_value(&self, now: Ts) -> Value {
        let mut fields = Vec::with_capacity(25);
        self.push_fields(&mut fields);
        let held_s = dur_seconds(now.sub_ns(self.acquired_at));
        let remaining_s = dur_seconds(self.expires_at.sub_ns(now));
        fields.push(("held_s", json!(held_s)));
        fields.push(("remaining_s", json!(remaining_s)));
        if self.state == LeaseState::Yielding {
            let grace_s = self
                .yield_by
                .map(|y| dur_seconds(y.sub_ns(now)).max(0))
                .unwrap_or(0);
            if grace_s != 0 {
                fields.push(("grace_s", json!(grace_s)));
            }
        }
        gojson::obj(fields)
    }
}

#[derive(Clone, Debug)]
struct Entry {
    seq: u64,
    enqueued_at: Ts,
    expires_at: Ts,
    gpu: String,
    owner: String,
    holder: String,
    band: Band,
    share: f64,
    due_at: Option<Ts>,
    estimate_s: i64,
    yield_mode: String,
    serves: String,
    model: String,
    vram_mb: i64,
    reserved: bool,
}

impl Entry {
    fn push_fields(&self, out: &mut Vec<(&'static str, Value)>) {
        out.push(("seq", json!(self.seq)));
        out.push(("enqueued_at", json!(self.enqueued_at.to_rfc3339())));
        out.push(("expires_at", json!(self.expires_at.to_rfc3339())));
        out.push(("gpu", json!(self.gpu)));
        out.push(("owner", json!(self.owner)));
        out.push(("holder", json!(self.holder)));
        out.push(("band", json!(self.band.as_str())));
        out.push(("share", gojson::float(self.share)));
        if let Some(t) = self.due_at {
            out.push(("due_at", json!(t.to_rfc3339())));
        }
        if self.estimate_s != 0 {
            out.push(("estimate_s", json!(self.estimate_s)));
        }
        out.push(("yield", json!(self.yield_mode)));
        if !self.serves.is_empty() {
            out.push(("serves", json!(self.serves)));
        }
        out.push(("model", json!(self.model)));
        out.push(("vram_mb", json!(self.vram_mb)));
        if self.reserved {
            out.push(("reserved", json!(true)));
        }
    }

    fn to_value(&self) -> Value {
        let mut fields = Vec::with_capacity(15);
        self.push_fields(&mut fields);
        gojson::obj(fields)
    }
}

#[derive(Clone, Debug)]
struct QueueStatus {
    entry: Entry,
    position: i64,
    wait_s: i64,
    bucket: i64,
    floored: bool,
}

impl QueueStatus {
    fn to_value(&self) -> Value {
        let mut fields = Vec::with_capacity(19);
        self.entry.push_fields(&mut fields);
        fields.push(("position", json!(self.position)));
        fields.push(("wait_s", json!(self.wait_s)));
        fields.push(("bucket", json!(self.bucket)));
        if self.floored {
            fields.push(("floored", json!(true)));
        }
        gojson::obj(fields)
    }
}

#[derive(Clone, Debug)]
struct Account {
    owner: String,
    value: f64,
    seen_at: Ts,
}

impl Account {
    fn to_value(&self) -> Value {
        gojson::obj(vec![
            ("owner", json!(self.owner)),
            ("value", gojson::float(self.value)),
            ("seen_at", json!(self.seen_at.to_rfc3339())),
        ])
    }
}

#[derive(Clone, Debug, Default)]
struct CardState {
    gpu: String,
    loaded: Vec<Loaded>,
    observed: bool,
    reported: Vec<Loaded>,
}

#[derive(Clone, Debug)]
struct ModelCost {
    model: String,
    seconds: f64,
}

impl ModelCost {
    fn to_value(&self) -> Value {
        gojson::obj(vec![
            ("model", json!(self.model)),
            ("seconds", gojson::float(self.seconds)),
        ])
    }
}

#[derive(Clone, Debug)]
struct RunReport {
    kind: String,
    peak_mb: i64,
    end: String,
}

fn parse_run_end(s: &str) -> Result<String, String> {
    match s {
        END_SELF | END_CAP | END_SIGNAL => Ok(s.to_string()),
        _ => Err(format!(
            "{} is not a way a run ends (self, cap, signal)",
            sys::go_quote(s)
        )),
    }
}

#[derive(Clone, Debug)]
struct RunRecord {
    peak_mb: i64,
    cap_mb: i64,
    end: String,
    at: Ts,
}

impl RunRecord {
    fn to_value(&self) -> Value {
        gojson::obj(vec![
            ("peak_mb", json!(self.peak_mb)),
            ("cap_mb", json!(self.cap_mb)),
            ("end", json!(self.end)),
            ("at", json!(self.at.to_rfc3339())),
        ])
    }
}

#[derive(Clone, Debug)]
struct KindRuns {
    kind: String,
    runs: Vec<RunRecord>,
}

impl KindRuns {
    fn to_value(&self) -> Value {
        gojson::obj(vec![
            ("kind", json!(self.kind)),
            (
                "runs",
                Value::Array(self.runs.iter().map(|r| r.to_value()).collect()),
            ),
        ])
    }
}

#[derive(Clone, Debug)]
struct KindGrant {
    kind: String,
    runs: i64,
    natural: i64,
    killed: i64,
    peak_mb: i64,
    grant_mb: i64,
}

impl KindGrant {
    fn to_value(&self) -> Value {
        gojson::obj(vec![
            ("kind", json!(self.kind)),
            ("runs", json!(self.runs)),
            ("natural", json!(self.natural)),
            ("killed", json!(self.killed)),
            ("peak_mb", json!(self.peak_mb)),
            ("grant_mb", json!(self.grant_mb)),
        ])
    }
}

#[derive(Clone, Debug)]
struct YieldRecord {
    at: Ts,
    gpu: String,
    token: u64,
    owner: String,
    holder: String,
    band: Band,
    yield_mode: String,
    held_s: i64,
    waiter_owner: String,
    waiter_holder: String,
    waiter_band: Band,
    rule: String,
    limit_s: i64,
}

impl YieldRecord {
    fn to_value(&self) -> Value {
        let mut fields = vec![
            ("at", json!(self.at.to_rfc3339())),
            ("gpu", json!(self.gpu)),
            ("token", json!(self.token)),
            ("owner", json!(self.owner)),
        ];
        if !self.holder.is_empty() {
            fields.push(("holder", json!(self.holder)));
        }
        fields.push(("band", json!(self.band.as_str())));
        fields.push(("yield", json!(self.yield_mode)));
        fields.push(("held_s", json!(self.held_s)));
        if !self.waiter_owner.is_empty() {
            fields.push(("waiter_owner", json!(self.waiter_owner)));
        }
        if !self.waiter_holder.is_empty() {
            fields.push(("waiter_holder", json!(self.waiter_holder)));
        }
        if self.waiter_band != Band::Unset {
            fields.push(("waiter_band", json!(self.waiter_band.as_str())));
        }
        fields.push(("rule", json!(self.rule)));
        if self.limit_s != 0 {
            fields.push(("limit_s", json!(self.limit_s)));
        }
        gojson::obj(fields)
    }
}

#[derive(Clone, Debug)]
struct Refusal {
    code: String,
    message: String,
}

impl Refusal {
    fn to_value(&self) -> Value {
        gojson::obj(vec![
            ("code", json!(self.code)),
            ("message", json!(self.message)),
        ])
    }
}

fn not_arbiter_refusal() -> Refusal {
    Refusal {
        code: CODE_NOT_ARBITER.to_string(),
        message: "this server is not the arbiter of its data dir. Ask the coppice server that is running.".to_string(),
    }
}

#[derive(Clone, Debug)]
struct State {
    policy: Policy,
    cards: Vec<Card>,
    leases: Vec<Lease>,
    queue: Vec<Entry>,
    usage: Vec<Account>,
    usage_at: Option<Ts>,
    card_states: Vec<CardState>,
    switch_costs: Vec<ModelCost>,
    ram_free_mb: i64,
    ram_known: bool,
    runs: Vec<KindRuns>,
    yields: Vec<YieldRecord>,
    epoch: u64,
    next_token: u64,
    next_seq: u64,
}

impl State {
    fn new(policy: Policy, cards: Vec<Card>) -> State {
        State {
            policy,
            cards,
            leases: Vec::new(),
            queue: Vec::new(),
            usage: Vec::new(),
            usage_at: None,
            card_states: Vec::new(),
            switch_costs: Vec::new(),
            ram_free_mb: 0,
            ram_known: false,
            runs: Vec::new(),
            yields: Vec::new(),
            epoch: 0,
            next_token: 1,
            next_seq: 1,
        }
    }

    fn with_policy(&self, policy: Policy, cards: Vec<Card>) -> State {
        let mut c = self.clone();
        c.policy = policy;
        c.cards = cards;
        c
    }

    fn card(&self, gpu: &str) -> Option<&Card> {
        if gpu.is_empty() {
            let mut only: Option<&Card> = None;
            for c in &self.cards {
                if c.is_ram() {
                    continue;
                }
                if only.is_some() {
                    return None;
                }
                only = Some(c);
            }
            return only;
        }
        self.cards.iter().find(|c| c.gpu == gpu)
    }

    fn free(&self, card: &Card) -> i64 {
        let mut free = card.vram_total_mb;
        for l in &self.leases {
            if l.gpu == card.gpu {
                free -= need(l.vram_mb, card);
            }
        }
        free
    }

    fn backfilled(&self, card: &Card) -> i64 {
        let mut n = 0;
        for l in &self.leases {
            if l.gpu == card.gpu && l.backfill {
                n += need(l.vram_mb, card);
            }
        }
        n
    }

    fn account_mut(&mut self, o: &str) -> &mut Account {
        match self.usage.binary_search_by(|a| a.owner.as_str().cmp(o)) {
            Ok(i) => &mut self.usage[i],
            Err(i) => {
                self.usage.insert(
                    i,
                    Account {
                        owner: o.to_string(),
                        value: 0.0,
                        seen_at: Ts(0),
                    },
                );
                &mut self.usage[i]
            }
        }
    }

    fn usage_of(&self, o: &str) -> f64 {
        self.usage
            .iter()
            .find(|a| a.owner == o)
            .map(|a| a.value)
            .unwrap_or(0.0)
    }

    fn decay(&mut self, now: Ts) {
        let half = self.policy.usage_half_life_ns;
        let Some(at) = self.usage_at else {
            return;
        };
        if half <= 0 || now <= at {
            return;
        }
        let factor = 0.5_f64.powf(now.sub_secs_f64(at) / (half as f64 / 1e9));
        for a in &mut self.usage {
            a.value *= factor;
        }
    }

    fn accrue(&mut self, now: Ts) {
        let Some(at) = self.usage_at else {
            self.usage_at = Some(now);
            return;
        };
        if now <= at {
            return;
        }
        self.decay(now);
        let charges: Vec<(String, f64, Ts)> = self
            .leases
            .iter()
            .filter_map(|l| {
                let card = self.card(&l.gpu)?;
                if card.vram_total_mb <= 0 {
                    return None;
                }
                let from = at.max(l.acquired_at);
                let to = now.min(l.expires_at);
                if to <= from {
                    return None;
                }
                let add = to.sub_secs_f64(from) * (need(l.vram_mb, card) as f64)
                    / (card.vram_total_mb as f64);
                Some((l.owner.clone(), add, to))
            })
            .collect();
        for (owner, add, to) in charges {
            let a = self.account_mut(&owner);
            a.value += add;
            a.seen_at = to;
        }
        self.usage_at = Some(now);
    }

    fn fair_share(&self, o: &str, now: Ts) -> f64 {
        let total: f64 = self.usage.iter().map(|a| a.value).sum();
        if total <= 0.0 {
            return 1.0;
        }
        let (share, _) = self.policy.rule(o);
        let mut shares = share;
        for a in &self.usage {
            if a.owner == o || now.sub_ns(a.seen_at) > self.policy.usage_half_life_ns {
                continue;
            }
            let (other, _) = self.policy.rule(&a.owner);
            shares += other;
        }
        2.0_f64.powf(-(self.usage_of(o) / total) / (share / shares))
    }

    fn card_state_mut(&mut self, gpu: &str) -> &mut CardState {
        match self
            .card_states
            .binary_search_by(|cs| cs.gpu.as_str().cmp(gpu))
        {
            Ok(i) => &mut self.card_states[i],
            Err(i) => {
                self.card_states.insert(
                    i,
                    CardState {
                        gpu: gpu.to_string(),
                        ..Default::default()
                    },
                );
                &mut self.card_states[i]
            }
        }
    }

    fn resident(&self, gpu: &str) -> (&[Loaded], &'static str) {
        if let Some(c) = self.card(gpu) {
            if c.is_ram() {
                return (&[], SOURCE_REPORTED);
            }
        }
        for cs in &self.card_states {
            if cs.gpu != gpu {
                continue;
            }
            if cs.observed {
                return (&cs.loaded, SOURCE_OBSERVED);
            }
            return (&cs.reported, SOURCE_REPORTED);
        }
        (&[], SOURCE_REPORTED)
    }

    fn is_loaded(&self, gpu: &str, model: &str) -> bool {
        let (loaded, _) = self.resident(gpu);
        loaded.iter().any(|l| l.model == model)
    }

    fn unleased(&self, gpu: &str) -> Vec<Loaded> {
        let (loaded, _) = self.resident(gpu);
        let mut out = Vec::new();
        for m in loaded {
            let held = self
                .leases
                .iter()
                .any(|l| l.gpu == gpu && l.model == m.model);
            if !held {
                out.push(m.clone());
            }
        }
        out
    }

    fn report(&mut self, gpu: &str) {
        if let Some(c) = self.card(gpu) {
            if c.is_ram() {
                return;
            }
        }
        let mut models: Vec<Loaded> = Vec::new();
        for l in &self.leases {
            if l.gpu != gpu || l.model.is_empty() {
                continue;
            }
            if let Some(m) = models.iter_mut().find(|m| m.model == l.model) {
                m.vram_mb += l.vram_mb;
            } else {
                models.push(Loaded {
                    model: l.model.clone(),
                    vram_mb: l.vram_mb,
                });
            }
        }
        if models.is_empty() {
            return;
        }
        sort_loaded(&mut models);
        self.card_state_mut(gpu).reported = models;
    }

    fn switch_cost_ns(&self, model: &str) -> i128 {
        for c in &self.switch_costs {
            if c.model == model {
                return (c.seconds * NS_PER_SEC as f64) as i128;
            }
        }
        self.policy.switch_cost_ns
    }

    fn set_switch_cost(&mut self, model: &str, seconds: f64) {
        if model.is_empty() || seconds <= 0.0 || !seconds.is_finite() {
            return;
        }
        let clamped = seconds.clamp(MIN_SWITCH_COST_S, MAX_SWITCH_COST_S);
        match self
            .switch_costs
            .binary_search_by(|c| c.model.as_str().cmp(model))
        {
            Ok(i) => self.switch_costs[i].seconds = clamped,
            Err(i) => self.switch_costs.insert(
                i,
                ModelCost {
                    model: model.to_string(),
                    seconds: clamped,
                },
            ),
        }
    }

    fn affinity(&self, e: &Entry, now: Ts) -> i32 {
        if e.model.is_empty() {
            return 0;
        }
        if self.is_loaded(&e.gpu, &e.model)
            || now.sub_ns(e.enqueued_at) > self.switch_cost_ns(&e.model)
        {
            1
        } else {
            0
        }
    }

    fn floored(&self, e: &Entry, now: Ts) -> bool {
        e.band == Band::Scavenger
            && self.policy.scavenger_floor_ns > 0
            && now.sub_ns(e.enqueued_at) >= self.policy.scavenger_floor_ns
    }

    fn rank(&self, e: &Entry, now: Ts) -> i32 {
        if self.floored(e, now) {
            2 * (Band::Lead as i32) + 1
        } else {
            2 * (e.band as i32)
        }
    }

    fn order_key(&self, e: &Entry, now: Ts) -> OrderKey {
        let p = &self.policy;
        let effective = p.weight_fairshare * self.fair_share(&e.owner, now)
            + p.weight_age * age_factor(now.sub_ns(e.enqueued_at), p.age_full_ns);
        OrderKey {
            rank: self.rank(e, now),
            bucket: (effective / BUCKET_STEP).floor() as i64,
            laxity: laxity_of(e, now),
            affinity: self.affinity(e, now),
            enqueued: e.enqueued_at,
            seq: e.seq,
        }
    }

    fn ordered(&self, card: &Card, now: Ts) -> Vec<Entry> {
        let mut items: Vec<(OrderKey, Entry)> = self
            .queue
            .iter()
            .filter(|e| e.gpu == card.gpu)
            .map(|e| (self.order_key(e, now), e.clone()))
            .collect();
        items.sort_by(|(a, _), (b, _)| a.cmp_order(b));
        items.into_iter().map(|(_, e)| e).collect()
    }

    fn next_release(&self, card: &Card, now: Ts) -> Option<(i64, &'static str)> {
        let mut best: Option<(i128, &'static str)> = None;
        let mut offer = |at: Ts, reason: &'static str| {
            let d = at.sub_ns(now);
            if d < 0 {
                return;
            }
            if best.map(|(b, _)| d < b).unwrap_or(true) {
                best = Some((d, reason));
            }
        };
        let queue = self.ordered(card, now);
        for l in &self.leases {
            if l.gpu != card.gpu {
                continue;
            }
            if l.state == LeaseState::Yielding {
                if let Some(y) = l.yield_by {
                    offer(y, WHY_YIELD);
                }
                continue;
            }
            if l.estimate_s > 0 {
                offer(l.acquired_at.add_secs(l.estimate_s), WHY_DECLARED);
            }
            if l.band == Band::Interactive
                || l.yield_mode == YIELD_HOLD
                || l.yield_mode == YIELD_SERVE
            {
                continue;
            }
            for w in &queue {
                if l.band == w.band || (l.band == Band::Lead && self.floored(w, now)) {
                    let mut at = l.acquired_at.add_ns(self.policy.max_hold_ns);
                    if at < now {
                        at = now;
                    }
                    offer(at, WHY_MAX_HOLD);
                    break;
                }
            }
        }
        best.map(|(d, why)| (dur_seconds(d), why))
    }

    fn card_queue_statuses(&self, card: &Card, now: Ts) -> Vec<QueueStatus> {
        self.ordered(card, now)
            .into_iter()
            .enumerate()
            .map(|(i, e)| {
                let wait_s = dur_seconds(now.sub_ns(e.enqueued_at));
                let bucket = self.order_key(&e, now).bucket;
                let floored = self.floored(&e, now);
                QueueStatus {
                    entry: e,
                    position: (i + 1) as i64,
                    wait_s,
                    bucket,
                    floored,
                }
            })
            .collect()
    }

    fn status_value(&self, now: Ts, refused: Option<&Refusal>, notes: &[String]) -> Value {
        let mut cards = Vec::with_capacity(self.cards.len());
        for card in &self.cards {
            let (loaded, source) = self.resident(&card.gpu);
            let unleased = self.unleased(&card.gpu);
            let leases: Vec<Value> = self
                .leases
                .iter()
                .filter(|l| l.gpu == card.gpu)
                .map(|l| l.to_status_value(now))
                .collect();
            let queue: Vec<Value> = self
                .card_queue_statuses(card, now)
                .iter()
                .map(|q| q.to_value())
                .collect();
            let next_rel = self.next_release(card, now);

            let mut cf = vec![
                ("host", json!(card.host)),
                ("gpu", json!(card.gpu)),
                ("vram_total_mb", json!(card.vram_total_mb)),
                ("vram_free_mb", json!(self.free(card))),
                (
                    "loaded",
                    Value::Array(loaded.iter().map(|m| m.to_value()).collect()),
                ),
                ("resident_source", json!(source)),
            ];
            if !unleased.is_empty() {
                cf.push((
                    "unleased",
                    Value::Array(unleased.iter().map(|m| m.to_value()).collect()),
                ));
            }
            cf.push(("leases", Value::Array(leases)));
            cf.push(("queue", Value::Array(queue)));
            match next_rel {
                Some((secs, why)) => {
                    cf.push(("next_release_s", json!(secs)));
                    if !why.is_empty() {
                        cf.push(("next_release_why", json!(why)));
                    }
                }
                None => {
                    cf.push(("next_release_s", Value::Null));
                }
            }
            cards.push(gojson::obj(cf));
        }

        let mut out = Vec::new();
        if let Some(r) = refused {
            out.push(("refused", r.to_value()));
        }
        out.push(("epoch", json!(self.epoch)));
        out.push(("now", json!(now.to_rfc3339())));
        out.push(("cards", Value::Array(cards)));
        if !self.yields.is_empty() {
            out.push((
                "yields",
                Value::Array(self.yields.iter().map(|y| y.to_value()).collect()),
            ));
        }
        if !notes.is_empty() {
            out.push(("notes", json!(notes)));
        }
        gojson::obj(out)
    }

    fn ads_values(&self, owner_at_keyboard: bool) -> Vec<Value> {
        let ram = if self.ram_known {
            self.ram_free_mb
        } else {
            RAM_NOT_KNOWN
        };
        let mut out = Vec::with_capacity(self.cards.len());
        for card in &self.cards {
            let (loaded, source) = self.resident(&card.gpu);
            let names: Vec<Value> = loaded.iter().map(|l| json!(l.model)).collect();
            let depth = self.queue.iter().filter(|e| e.gpu == card.gpu).count() as i64;
            let models: Vec<Value> = card
                .models
                .as_deref()
                .unwrap_or(&[])
                .iter()
                .map(|m| json!(m))
                .collect();
            let place = self.policy.place.or_default().as_str();
            let mut fields = vec![
                ("host", json!(card.host)),
                ("gpu", json!(card.gpu)),
                ("endpoint", json!(card.endpoint)),
                ("backend", json!(card.backend)),
                ("vram_total_mb", json!(card.vram_total_mb)),
                ("vram_free_mb", json!(self.free(card))),
                ("ram_free_mb", json!(ram)),
                ("resident", Value::Array(names)),
                ("resident_source", json!(source)),
                ("models", Value::Array(models)),
                ("owner_at_keyboard", json!(owner_at_keyboard)),
            ];
            if !place.is_empty() {
                fields.push(("place", json!(place)));
            }
            fields.push(("offered", json!(self.policy.offered)));
            fields.push(("remote_ceiling", json!(self.policy.remote_ceiling.as_str())));
            fields.push(("queue_depth", json!(depth)));
            fields.push(("epoch", json!(self.epoch)));
            out.push(gojson::obj(fields));
        }
        out
    }

    fn learned_grant_mb(&self, kind: &str, fallback_mb: i64) -> (i64, i64) {
        let mut natural = 0i64;
        let mut peak = 0i64;
        let mut floor = 0i64;
        if let Some(k) = self.runs.iter().find(|k| k.kind == kind) {
            for r in &k.runs {
                match r.end.as_str() {
                    END_SELF => {
                        natural += 1;
                        peak = peak.max(r.peak_mb);
                    }
                    END_CAP => {
                        floor = floor.max(2 * r.cap_mb);
                    }
                    _ => {}
                }
            }
        }
        let mut mb = fallback_mb;
        if natural >= RUN_GRANT_NATURAL {
            mb = peak * 5 / 4 + RUN_GRANT_STEP_MB;
            mb = (mb + RUN_GRANT_STEP_MB - 1) / RUN_GRANT_STEP_MB * RUN_GRANT_STEP_MB;
            mb = mb.max(RUN_GRANT_MIN_MB);
        }
        mb = mb.max(floor);
        if let Some(c) = self.card(RAM_CARD) {
            if c.vram_total_mb > 0 {
                mb = mb.min(c.vram_total_mb);
            }
        }
        (mb, natural)
    }

    fn kind_grants(&self) -> Vec<KindGrant> {
        let mut out = Vec::with_capacity(self.runs.len());
        for k in &self.runs {
            let mut natural = 0i64;
            let mut killed = 0i64;
            let mut peak_mb = 0i64;
            for r in &k.runs {
                match r.end.as_str() {
                    END_SELF => {
                        natural += 1;
                        peak_mb = peak_mb.max(r.peak_mb);
                    }
                    END_CAP => {
                        killed += 1;
                    }
                    _ => {}
                }
            }
            let (grant_mb, _) = self.learned_grant_mb(&k.kind, FALLBACK_GRANT_MB);
            out.push(KindGrant {
                kind: k.kind.clone(),
                runs: k.runs.len() as i64,
                natural,
                killed,
                peak_mb,
                grant_mb,
            });
        }
        out
    }

    fn snapshot_bytes(&self) -> Vec<u8> {
        let mut fields = vec![
            ("v", json!(SNAPSHOT_VERSION)),
            ("epoch", json!(self.epoch)),
            ("next_token", json!(self.next_token)),
            ("next_seq", json!(self.next_seq)),
        ];
        if !self.leases.is_empty() {
            fields.push((
                "leases",
                Value::Array(self.leases.iter().map(|l| l.to_value()).collect()),
            ));
        }
        if !self.queue.is_empty() {
            fields.push((
                "queue",
                Value::Array(self.queue.iter().map(|e| e.to_value()).collect()),
            ));
        }
        if !self.usage.is_empty() {
            fields.push((
                "usage",
                Value::Array(self.usage.iter().map(|a| a.to_value()).collect()),
            ));
        }
        if let Some(t) = self.usage_at {
            fields.push(("usage_at", json!(t.to_rfc3339())));
        }
        let card_states: Vec<Value> = self
            .card_states
            .iter()
            .filter(|cs| !cs.reported.is_empty())
            .map(|cs| {
                gojson::obj(vec![
                    ("gpu", json!(cs.gpu)),
                    (
                        "reported",
                        Value::Array(cs.reported.iter().map(|m| m.to_value()).collect()),
                    ),
                ])
            })
            .collect();
        if !card_states.is_empty() {
            fields.push(("card_states", Value::Array(card_states)));
        }
        if !self.switch_costs.is_empty() {
            fields.push((
                "switch_costs",
                Value::Array(self.switch_costs.iter().map(|c| c.to_value()).collect()),
            ));
        }
        if !self.runs.is_empty() {
            fields.push((
                "runs",
                Value::Array(self.runs.iter().map(|r| r.to_value()).collect()),
            ));
        }
        if !self.yields.is_empty() {
            fields.push((
                "yields",
                Value::Array(self.yields.iter().map(|y| y.to_value()).collect()),
            ));
        }
        let mut s = gojson::marshal_indent(&gojson::obj(fields), "  ");
        s.push('\n');
        s.into_bytes()
    }

    fn load_snapshot(raw: &[u8], policy: Policy, cards: Vec<Card>) -> Result<State, String> {
        let text =
            std::str::from_utf8(raw).map_err(|e| format!("the ledger file cannot be read: {e}"))?;
        let pairs = proto::object_pairs(text)
            .ok_or_else(|| "the ledger file cannot be read: expected JSON object".to_string())?;
        let mut v: i64 = 0;
        let mut epoch: u64 = 0;
        let mut next_token: u64 = 0;
        let mut next_seq: u64 = 0;
        let mut leases: Vec<Lease> = Vec::new();
        let mut queue: Vec<Entry> = Vec::new();
        let mut usage: Vec<Account> = Vec::new();
        let mut usage_at: Option<Ts> = None;
        let mut card_states: Vec<CardState> = Vec::new();
        let mut switch_costs: Vec<ModelCost> = Vec::new();
        let mut runs: Vec<KindRuns> = Vec::new();
        let mut yields: Vec<YieldRecord> = Vec::new();

        for (k, rv) in pairs {
            let t = rv.get();
            if proto::equal_fold(&k, "v") {
                if let Some(n) = parse_json_i64(t)? {
                    v = n;
                }
            } else if proto::equal_fold(&k, "epoch") {
                if let Some(n) = parse_json_u64(t)? {
                    epoch = n;
                }
            } else if proto::equal_fold(&k, "next_token") {
                if let Some(n) = parse_json_u64(t)? {
                    next_token = n;
                }
            } else if proto::equal_fold(&k, "next_seq") {
                if let Some(n) = parse_json_u64(t)? {
                    next_seq = n;
                }
            } else if proto::equal_fold(&k, "leases") {
                leases = parse_json_array(t, parse_lease)?;
            } else if proto::equal_fold(&k, "queue") {
                queue = parse_json_array(t, parse_entry)?;
            } else if proto::equal_fold(&k, "usage") {
                usage = parse_json_array(t, parse_account)?;
            } else if proto::equal_fold(&k, "usage_at") {
                if let Some(s) = parse_json_str(t)? {
                    usage_at = parse_rfc3339(&s)?;
                }
            } else if proto::equal_fold(&k, "card_states") {
                card_states = parse_json_array(t, parse_card_state)?;
            } else if proto::equal_fold(&k, "switch_costs") {
                switch_costs = parse_json_array(t, parse_model_cost)?;
            } else if proto::equal_fold(&k, "runs") {
                runs = parse_json_array(t, parse_kind_runs)?;
            } else if proto::equal_fold(&k, "yields") {
                yields = parse_json_array(t, parse_yield_record)?;
            } else {
                return Err(format!(
                    "the ledger file cannot be read: json: unknown field {}",
                    sys::go_quote(&k)
                ));
            }
        }
        if v != SNAPSHOT_VERSION {
            return Err(format!(
                "the ledger file has version {v}; this binary reads version {SNAPSHOT_VERSION}"
            ));
        }
        let mut s = State::new(policy, cards);
        s.epoch = epoch;
        s.next_token = next_token.max(1);
        s.next_seq = next_seq.max(1);
        s.usage_at = usage_at;
        s.usage = usage;
        s.switch_costs = switch_costs;
        s.runs = runs;
        s.yields = yields;
        for l in leases {
            let tok = l.token;
            if !l.gpu.is_empty() && s.card(&l.gpu).is_some() {
                s.leases.push(l);
            }
            s.next_token = s.next_token.max(tok.saturating_add(1));
        }
        for e in queue {
            let seq = e.seq;
            if !e.gpu.is_empty() && s.card(&e.gpu).is_some() {
                s.queue.push(e);
            }
            s.next_seq = s.next_seq.max(seq.saturating_add(1));
        }
        for cs in card_states {
            if !cs.gpu.is_empty() && s.card(&cs.gpu).is_some() {
                s.card_states.push(CardState {
                    gpu: cs.gpu,
                    loaded: Vec::new(),
                    observed: false,
                    reported: cs.reported,
                });
            }
        }
        Ok(s)
    }
}

fn need(vram_mb: i64, card: &Card) -> i64 {
    if vram_mb <= 0 {
        card.vram_total_mb
    } else {
        vram_mb
    }
}

fn age_factor(wait_ns: i128, full_ns: i128) -> f64 {
    if wait_ns <= 0 {
        return 0.0;
    }
    if full_ns <= 0 || wait_ns >= full_ns {
        return 1.0;
    }
    (wait_ns as f64) / (full_ns as f64)
}

fn laxity_of(e: &Entry, now: Ts) -> f64 {
    match e.due_at {
        None => f64::INFINITY,
        Some(due) => due.sub_secs_f64(now) - e.estimate_s as f64,
    }
}

#[derive(Clone, Copy, Debug)]
struct OrderKey {
    rank: i32,
    bucket: i64,
    laxity: f64,
    affinity: i32,
    enqueued: Ts,
    seq: u64,
}

impl OrderKey {
    fn cmp_order(&self, o: &OrderKey) -> std::cmp::Ordering {
        o.rank
            .cmp(&self.rank)
            .then_with(|| o.bucket.cmp(&self.bucket))
            .then_with(|| self.laxity.total_cmp(&o.laxity))
            .then_with(|| o.affinity.cmp(&self.affinity))
            .then_with(|| self.enqueued.cmp(&o.enqueued))
            .then_with(|| self.seq.cmp(&o.seq))
    }
}

fn http_url(s: &str) -> bool {
    let s = s.trim();
    if s.chars().any(|c| (c as u32) < 0x20 || c as u32 == 0x7f) {
        return false;
    }
    let rest = if let Some(r) = s.strip_prefix("http://") {
        r
    } else if let Some(r) = s.strip_prefix("https://") {
        r
    } else {
        return false;
    };
    let end = rest.find(['/', '?', '#']).unwrap_or(rest.len());
    !rest[..end].is_empty()
}

#[derive(Clone, Debug, Default)]
struct Claim {
    owner: String,
    holder: String,
    gpu: String,
    model: String,
    operator: bool,
    band: Band,
    vram_mb: i64,
    estimate_s: i64,
    due_in_ns: i128,
    yield_mode: String,
    serves: String,
    reach: Reach,
}

enum Event {
    Claim(Claim),
    Renew {
        token: u64,
        load_s: f64,
    },
    Release {
        token: u64,
        run: Option<RunReport>,
    },
    Tick,
    Observe {
        gpu: String,
        loaded: Vec<Loaded>,
        loaded_known: bool,
        ram_free_mb: i64,
        ram_known: bool,
    },
    ArbiterStart,
}

enum Effect {
    Refuse { code: &'static str, message: String },
    Lower(String),
    Grant(Lease),
    Queue { entry: Entry },
    Renewed(Lease),
    LeaseLost(u64),
    Unload { gpu: String, model: String },
    Yield,
    Revoke,
    Persist,
    Notify,
}

fn admit(p: &Policy, mut c: Claim) -> Result<(Claim, Vec<String>), (&'static str, String)> {
    if !owner_valid(&c.owner) {
        return Err((
            CODE_BAD_CLAIM,
            format!("{} is not an owner.", sys::go_quote(&c.owner)),
        ));
    }
    if c.vram_mb < 0 || c.estimate_s < 0 || c.due_in_ns < 0 {
        return Err((
            CODE_BAD_CLAIM,
            "vram_mb, estimate_s and due_in_s cannot be negative.".to_string(),
        ));
    }
    match c.yield_mode.as_str() {
        "" => c.yield_mode = YIELD_INTERRUPTIBLE.to_string(),
        YIELD_INTERRUPTIBLE | YIELD_HOLD => {}
        YIELD_SERVE => {
            if !http_url(&c.serves) {
                return Err((
                    CODE_BAD_CLAIM,
                    format!(
                        "a serving claim must name the http URL it serves, not {}.",
                        sys::go_quote(&c.serves)
                    ),
                ));
            }
            c.estimate_s = 0;
        }
        other => {
            return Err((
                CODE_BAD_CLAIM,
                format!(
                    "{} is not a yield. Use interruptible, hold or serve.",
                    sys::go_quote(other)
                ),
            ));
        }
    }
    if c.yield_mode != YIELD_SERVE && !c.serves.is_empty() {
        return Err((
            CODE_BAD_CLAIM,
            "only a serving claim (yield serve) names the endpoint it serves.".to_string(),
        ));
    }
    if owner_remote(&c.owner) && p.place > c.reach.or_default() {
        return Err((
            CODE_NOT_OFFERED,
            format!(
                "this machine is a {} place and the job's reach is {}: it may not run here.",
                p.place.as_str(),
                c.reach.or_default().as_str()
            ),
        ));
    }
    let mut notes = Vec::new();
    let (_, mut ceiling) = p.rule(&c.owner);
    if c.operator && owner_kind(&c.owner) == KIND_LOCAL {
        ceiling = Band::Interactive;
    }
    if c.band == Band::Unset {
        c.band = Band::Lead.min(ceiling);
    } else if c.band > ceiling {
        c.band = ceiling;
        notes.push(format!("band lowered to {}", ceiling.as_str()));
    }
    let limit = dur_seconds(p.max_declared_hold_ns);
    if c.estimate_s > limit {
        c.estimate_s = limit;
        notes.push(format!("estimate lowered to {limit}"));
    }
    if c.yield_mode == YIELD_HOLD && c.estimate_s == 0 {
        c.estimate_s = dur_seconds(p.max_hold_ns);
    }
    Ok((c, notes))
}

struct Stepper {
    s: State,
    now: Ts,
    fx: Vec<Effect>,
    changed: bool,
    notify: bool,
    renewed: u64,
    granted: Vec<Lease>,
    ram_granted: i64,
}

fn step(state: &State, ev: Event, now: Ts) -> (State, Vec<Effect>) {
    let mut st = Stepper {
        s: state.clone(),
        now,
        fx: Vec::new(),
        changed: false,
        notify: false,
        renewed: 0,
        granted: Vec::new(),
        ram_granted: 0,
    };
    if matches!(ev, Event::ArbiterStart) {
        st.start();
    }
    st.s.accrue(now);
    st.sweep();
    match ev {
        Event::Tick | Event::ArbiterStart => {}
        Event::Claim(c) => st.claim(c),
        Event::Renew { token, load_s } => st.renew(token, load_s),
        Event::Release { token, run } => st.release(token, run),
        Event::Observe {
            gpu,
            loaded,
            loaded_known,
            ram_free_mb,
            ram_known,
        } => st.observe(gpu, loaded, loaded_known, ram_free_mb, ram_known),
    }
    st.schedule();
    if st.renewed != 0 {
        if let Some(l) = st.s.leases.iter().find(|l| l.token == st.renewed).cloned() {
            st.fx.push(Effect::Renewed(l));
        }
    }
    if st.changed {
        st.fx.push(Effect::Persist);
        st.fx.push(Effect::Notify);
    } else if st.notify {
        st.fx.push(Effect::Notify);
    }
    (st.s, st.fx)
}

impl Stepper {
    fn start(&mut self) {
        self.s.epoch += 1;
        let expires = self.now.add_ns(self.s.policy.ttl_ns);
        for l in &mut self.s.leases {
            l.expires_at = expires;
        }
        for q in &mut self.s.queue {
            q.expires_at = expires;
        }
        self.s.decay(self.now);
        self.s.usage_at = Some(self.now);
        self.changed = true;
    }

    fn sweep(&mut self) {
        let mut kept_leases = Vec::with_capacity(self.s.leases.len());
        for l in std::mem::take(&mut self.s.leases) {
            if l.expires_at <= self.now {
                self.changed = true;
                continue;
            }
            if l.state == LeaseState::Yielding && l.yield_by.map(|y| y <= self.now).unwrap_or(true)
            {
                self.changed = true;
                self.fx.push(Effect::Revoke);
                continue;
            }
            kept_leases.push(l);
        }
        self.s.leases = kept_leases;

        let mut kept_queue = Vec::with_capacity(self.s.queue.len());
        for e in std::mem::take(&mut self.s.queue) {
            if e.expires_at <= self.now {
                self.changed = true;
                continue;
            }
            kept_queue.push(e);
        }
        self.s.queue = kept_queue;
    }

    fn low_ram(&self) -> bool {
        self.s.ram_known && self.s.ram_free_mb < self.s.policy.min_ram_free_mb
    }

    fn ram_short(&self, need_mb: i64) -> bool {
        self.s.ram_known
            && self.s.ram_free_mb - self.ram_granted < need_mb + self.s.policy.ram_reserve_mb
    }

    fn guard(&self, o: &str) -> Option<(&'static str, String)> {
        if !owner_remote(o) {
            return None;
        }
        let p = &self.s.policy;
        if !p.offered {
            return Some((
                CODE_NOT_OFFERED,
                "this machine does not offer its card to peers.".to_string(),
            ));
        }
        if !self.s.ram_known {
            return Some((
                CODE_LOW_RAM,
                "this machine could not read its free RAM, so it takes no remote claim."
                    .to_string(),
            ));
        }
        if self.s.ram_free_mb < p.min_ram_free_mb {
            return Some((
                CODE_LOW_RAM,
                format!(
                    "this machine has {} MiB of RAM free and keeps {} for its owner.",
                    self.s.ram_free_mb, p.min_ram_free_mb
                ),
            ));
        }
        None
    }

    fn renew(&mut self, token: u64, load_s: f64) {
        let idx = self.s.leases.iter().position(|l| l.token == token);
        let Some(i) = idx else {
            self.fx.push(Effect::LeaseLost(token));
            return;
        };
        let ttl = self.s.policy.ttl_ns;
        self.s.leases[i].expires_at = self.now.add_ns(ttl);
        let model = self.s.leases[i].model.clone();
        let is_remote = owner_remote(&self.s.leases[i].owner);
        self.s.set_switch_cost(&model, load_s);
        self.renewed = token;
        if is_remote && self.low_ram() {
            self.start_yield(token, RULE_LOW_RAM, None, 0);
        }
    }

    fn observe(
        &mut self,
        gpu: String,
        mut loaded: Vec<Loaded>,
        loaded_known: bool,
        ram_free_mb: i64,
        ram_known: bool,
    ) {
        self.s.ram_free_mb = ram_free_mb;
        self.s.ram_known = ram_known;
        if gpu.is_empty() || self.s.card(&gpu).is_none() {
            return;
        }
        let (before, src_before) = {
            let (l, s) = self.s.resident(&gpu);
            (l.to_vec(), s)
        };
        {
            let cs = self.s.card_state_mut(&gpu);
            if loaded_known {
                sort_loaded(&mut loaded);
                cs.loaded = loaded;
                cs.observed = true;
            } else {
                cs.loaded.clear();
                cs.observed = false;
            }
        }
        let (after, src_after) = self.s.resident(&gpu);
        if src_before != src_after || before.as_slice() != after {
            self.notify = true;
        }
    }

    fn claim(&mut self, c: Claim) {
        let (mut c, notes) = match admit(&self.s.policy, c) {
            Ok(v) => v,
            Err((code, message)) => {
                self.fx.push(Effect::Refuse { code, message });
                return;
            }
        };
        let Some(card) = self.s.card(&c.gpu).cloned() else {
            self.fx.push(Effect::Refuse {
                code: CODE_NO_SUCH_CARD,
                message: format!("this arbiter has no card {}.", sys::go_quote(&c.gpu)),
            });
            return;
        };
        c.gpu = card.gpu.clone();
        if card.is_ram() {
            if c.vram_mb <= 0 {
                self.fx.push(Effect::Refuse {
                    code: CODE_BAD_CLAIM,
                    message: "a claim on memory must say how much: give the size in MiB."
                        .to_string(),
                });
                return;
            }
            if owner_remote(&c.owner) {
                self.fx.push(Effect::Refuse {
                    code: CODE_NOT_OFFERED,
                    message: "this machine does not offer its memory to peers.".to_string(),
                });
                return;
            }
        }
        let n = need(c.vram_mb, &card);
        if n > card.vram_total_mb {
            self.fx.push(Effect::Refuse {
                code: CODE_BAD_CLAIM,
                message: format!(
                    "the claim needs {n} MiB and card {} has {}.",
                    card.gpu, card.vram_total_mb
                ),
            });
            return;
        }
        if let Some((code, message)) = self.guard(&c.owner) {
            let seqs: Vec<u64> = self
                .s
                .queue
                .iter()
                .filter(|q| q.owner == c.owner && q.holder == c.holder && q.gpu == c.gpu)
                .map(|q| q.seq)
                .collect();
            for seq in seqs {
                self.unqueue(seq);
            }
            self.fx.push(Effect::Refuse { code, message });
            return;
        }
        for note in notes {
            self.fx.push(Effect::Lower(note));
        }

        // Idempotent repeat for an active lease.
        let ttl = self.s.policy.ttl_ns;
        if let Some(l) = self
            .s
            .leases
            .iter_mut()
            .find(|l| l.owner == c.owner && l.holder == c.holder && l.gpu == c.gpu)
        {
            l.expires_at = self.now.add_ns(ttl);
            let lease = l.clone();
            self.fx.push(Effect::Grant(lease));
            return;
        }

        // Repeat for a waiting claim.
        let existing_seq = self
            .s
            .queue
            .iter_mut()
            .find(|q| q.owner == c.owner && q.holder == c.holder && q.gpu == c.gpu)
            .map(|q| {
                q.expires_at = self.now.add_ns(ttl);
                q.seq
            });
        if let Some(seq) = existing_seq {
            self.answer(&card, seq);
            return;
        }

        self.s.account_mut(&c.owner).seen_at = self.now;
        let (share, _) = self.s.policy.rule(&c.owner);
        let seq = self.s.next_seq;
        self.s.next_seq += 1;
        let e = Entry {
            seq,
            enqueued_at: self.now,
            expires_at: self.now.add_ns(ttl),
            gpu: c.gpu,
            owner: c.owner,
            holder: c.holder,
            band: c.band,
            share,
            due_at: if c.due_in_ns > 0 {
                Some(self.now.add_ns(c.due_in_ns))
            } else {
                None
            },
            estimate_s: c.estimate_s,
            yield_mode: c.yield_mode,
            serves: c.serves,
            model: c.model,
            vram_mb: c.vram_mb,
            reserved: false,
        };
        self.changed = true;
        self.s.queue.push(e);
        self.answer(&card, seq);
    }

    fn answer(&mut self, card: &Card, seq: u64) {
        self.schedule();
        let ordered = self.s.ordered(card, self.now);
        for q in ordered {
            if q.seq == seq {
                self.fx.push(Effect::Queue { entry: q });
                return;
            }
        }
    }

    fn schedule(&mut self) {
        let cards = self.s.cards.clone();
        for card in &cards {
            let ordered = self.s.ordered(card, self.now);
            for (i, e) in ordered.iter().enumerate() {
                let n = need(e.vram_mb, card);
                if n > self.s.free(card) {
                    self.make_room(card, e);
                    break;
                }
                if card.is_ram() && self.ram_short(n) {
                    self.backfill(card, e, &ordered[i + 1..]);
                    break;
                }
                self.unqueue(e.seq);
                let l = self.grant(e, card);
                self.fx.push(Effect::Grant(l));
            }
        }
    }

    fn backfill(&mut self, card: &Card, head: &Entry, rest: &[Entry]) {
        let head_need = need(head.vram_mb, card) + self.s.policy.ram_reserve_mb;
        for e in rest {
            if self.s.ram_free_mb - self.ram_granted + self.s.backfilled(card) >= head_need {
                return;
            }
            let n = need(e.vram_mb, card);
            if n > self.s.free(card) || self.ram_short(n) {
                continue;
            }
            self.unqueue(e.seq);
            let mut l = self.grant(e, card);
            l.backfill = true;
            if let Some(last) = self.s.leases.last_mut() {
                last.backfill = true;
            }
            if let Some(last) = self.granted.last_mut() {
                last.backfill = true;
            }
            self.fx.push(Effect::Grant(l));
        }
    }

    fn unqueue(&mut self, seq: u64) {
        self.s.queue.retain(|e| e.seq != seq);
        self.changed = true;
    }

    fn protected(&self, l: &Lease, by: Band) -> bool {
        if l.band != Band::Scavenger || by != Band::Lead {
            return false;
        }
        let min_run_end = l.acquired_at.add_ns(self.s.policy.min_run_ns);
        self.now < min_run_end || l.floor_until.map(|f| self.now < f).unwrap_or(false)
    }

    fn hold_limit_ns(&self, l: &Lease) -> i128 {
        if l.yield_mode == YIELD_HOLD {
            l.estimate_s as i128 * NS_PER_SEC
        } else {
            self.s.policy.max_hold_ns
        }
    }

    fn turn(&self, l: &Lease, w: &Entry) -> bool {
        let counts = l.band == w.band || (l.band == Band::Lead && self.s.floored(w, self.now));
        if l.band == Band::Interactive || l.yield_mode == YIELD_SERVE || !counts {
            return false;
        }
        self.now.sub_ns(l.acquired_at) >= self.hold_limit_ns(l)
    }

    fn start_yield(&mut self, token: u64, rule: &str, waiter: Option<&Entry>, limit_ns: i128) {
        for i in 0..self.s.leases.len() {
            if self.s.leases[i].token != token || self.s.leases[i].state != LeaseState::Held {
                continue;
            }
            let band = self.s.leases[i].band;
            let grace = self.s.policy.grace_ns(band);
            let yield_by = self.now.add_ns(grace);
            self.s.leases[i].state = LeaseState::Yielding;
            self.s.leases[i].yield_by = Some(yield_by);
            self.s.leases[i].cooperative = rule == RULE_HOLD;
            self.changed = true;
            let l = &self.s.leases[i];
            let why = YieldRecord {
                at: self.now,
                gpu: l.gpu.clone(),
                token: l.token,
                owner: l.owner.clone(),
                holder: l.holder.clone(),
                band: l.band,
                yield_mode: l.yield_mode.clone(),
                held_s: dur_seconds(self.now.sub_ns(l.acquired_at)),
                waiter_owner: waiter.map(|w| w.owner.clone()).unwrap_or_default(),
                waiter_holder: waiter.map(|w| w.holder.clone()).unwrap_or_default(),
                waiter_band: waiter.map(|w| w.band).unwrap_or(Band::Unset),
                rule: rule.to_string(),
                limit_s: if rule == RULE_HOLD {
                    dur_seconds(limit_ns)
                } else {
                    0
                },
            };
            self.s.yields.push(why);
            if self.s.yields.len() > YIELD_LOG_KEEP {
                let cut = self.s.yields.len() - YIELD_LOG_KEEP;
                self.s.yields.drain(..cut);
            }
            self.fx.push(Effect::Yield);
        }
    }

    fn make_room(&mut self, card: &Card, head: &Entry) {
        let mut shortfall = need(head.vram_mb, card) - self.s.free(card);
        let mut lower: Vec<Lease> = Vec::new();
        let mut same: Vec<Lease> = Vec::new();
        for l in &self.s.leases {
            if l.gpu != card.gpu {
                continue;
            }
            if l.state == LeaseState::Yielding {
                shortfall -= need(l.vram_mb, card);
                continue;
            }
            if head.band.may_preempt(l.band) {
                if !self.protected(l, head.band) {
                    lower.push(l.clone());
                }
            } else if self.turn(l, head) {
                same.push(l.clone());
            }
        }
        if shortfall <= 0 || lower.is_empty() && same.is_empty() {
            return;
        }
        let factors: BTreeMap<u64, f64> = lower
            .iter()
            .map(|l| (l.token, self.s.fair_share(&l.owner, self.now)))
            .collect();
        lower.sort_by(|a, b| {
            a.band
                .cmp(&b.band)
                .then_with(|| factors[&a.token].total_cmp(&factors[&b.token]))
                .then_with(|| b.token.cmp(&a.token))
        });
        same.sort_by(|a, b| {
            a.acquired_at
                .cmp(&b.acquired_at)
                .then_with(|| a.token.cmp(&b.token))
        });
        let cooperative: HashSet<u64> = same.iter().map(|l| l.token).collect();
        let mut candidates = lower;
        candidates.extend(same);
        let victims = choose_victims(&candidates, card, shortfall);
        let mut preempted = false;
        for v in victims {
            if cooperative.contains(&v.token) {
                let lim = self.hold_limit_ns(&v);
                self.start_yield(v.token, RULE_HOLD, Some(head), lim);
            } else {
                self.start_yield(v.token, RULE_PREEMPT, Some(head), 0);
                preempted = true;
            }
        }
        if !preempted {
            return;
        }
        for q in &mut self.s.queue {
            if q.seq == head.seq {
                q.reserved = true;
            }
        }
    }

    fn grant(&mut self, e: &Entry, card: &Card) -> Lease {
        let token = self.s.next_token;
        self.s.next_token += 1;
        let mut l = Lease {
            token,
            epoch: self.s.epoch,
            host: card.host.clone(),
            gpu: card.gpu.clone(),
            owner: e.owner.clone(),
            holder: e.holder.clone(),
            band: e.band,
            share: e.share,
            due_at: e.due_at,
            estimate_s: e.estimate_s,
            yield_mode: e.yield_mode.clone(),
            serves: e.serves.clone(),
            acquired_at: self.now,
            expires_at: self.now.add_ns(self.s.policy.ttl_ns),
            model: e.model.clone(),
            vram_mb: e.vram_mb,
            state: LeaseState::Held,
            yield_by: None,
            cooperative: false,
            floor_until: None,
            scope: String::new(),
            backfill: false,
        };
        if self.s.floored(e, self.now) {
            l.floor_until = Some(self.now.add_ns(self.s.policy.scavenger_floor_window_ns));
        }
        if card.is_ram() {
            self.ram_granted += need(e.vram_mb, card);
        }
        self.s.leases.push(l.clone());
        self.s.report(&card.gpu);
        self.granted.push(l.clone());
        self.changed = true;
        l
    }

    fn release(&mut self, token: u64, run: Option<RunReport>) {
        let Some(at) = self.s.leases.iter().position(|l| l.token == token) else {
            return;
        };
        let gone = self.s.leases.remove(at);
        self.changed = true;
        if gone.gpu == RAM_CARD {
            if let Some(rep) = run {
                self.record_run(gone.vram_mb, &rep);
            }
        }
        let Some(card) = self.s.card(&gone.gpu).cloned() else {
            return;
        };
        let before = self.granted.len();
        self.schedule();
        let newly_granted = self.granted[before..].to_vec();
        if self.must_unload(&gone, &card, &newly_granted) {
            self.fx.push(Effect::Unload {
                gpu: gone.gpu,
                model: gone.model,
            });
        }
    }

    fn must_unload(&self, gone: &Lease, card: &Card, granted: &[Lease]) -> bool {
        if gone.model.is_empty() {
            return false;
        }
        if self
            .s
            .leases
            .iter()
            .any(|l| l.gpu == card.gpu && l.model == gone.model)
        {
            return false;
        }
        for l in granted {
            if l.gpu == card.gpu {
                return l.model != gone.model;
            }
        }
        let q = self.s.ordered(card, self.now);
        if let Some(first) = q.first() {
            return first.model != gone.model;
        }
        false
    }

    fn record_run(&mut self, cap_mb: i64, rep: &RunReport) {
        if rep.kind.is_empty() || rep.kind.len() > RUN_KIND_MAX || rep.peak_mb <= 0 {
            return;
        }
        if parse_run_end(&rep.end).is_err() {
            return;
        }
        let rec = RunRecord {
            peak_mb: rep.peak_mb,
            cap_mb,
            end: rep.end.clone(),
            at: self.now,
        };
        let i = match self
            .s
            .runs
            .binary_search_by(|k| k.kind.as_str().cmp(&rep.kind))
        {
            Ok(i) => i,
            Err(i) => {
                self.s.runs.insert(
                    i,
                    KindRuns {
                        kind: rep.kind.clone(),
                        runs: Vec::new(),
                    },
                );
                i
            }
        };
        let mut kept: Vec<RunRecord> = self.s.runs[i]
            .runs
            .iter()
            .filter(|r| self.now.sub_ns(r.at) < RUN_BOOK_AGE_NS)
            .cloned()
            .collect();
        kept.push(rec);
        if kept.len() > RUN_BOOK_PER_KIND {
            let cut = kept.len() - RUN_BOOK_PER_KIND;
            kept.drain(..cut);
        }
        self.s.runs[i].runs = kept;
        self.changed = true;
    }
}

fn choose_victims(candidates: &[Lease], card: &Card, shortfall: i64) -> Vec<Lease> {
    let mut picked: Vec<Lease> = Vec::new();
    let mut freed = 0i64;
    for l in candidates {
        if freed >= shortfall {
            break;
        }
        picked.push(l.clone());
        freed += need(l.vram_mb, card);
    }
    if freed < shortfall {
        return Vec::new();
    }
    let mut i = 0;
    while i < picked.len() {
        let n = need(picked[i].vram_mb, card);
        if freed - n >= shortfall {
            freed -= n;
            picked.remove(i);
            continue;
        }
        i += 1;
    }
    picked
}

fn scopes_ended(prev: &State, next: &State) -> Vec<String> {
    let live: HashSet<u64> = next.leases.iter().map(|l| l.token).collect();
    prev.leases
        .iter()
        .filter(|l| !l.scope.is_empty() && !live.contains(&l.token))
        .map(|l| l.scope.clone())
        .collect()
}

// --- JSON strict decoders matching Go's encoding/json DisallowUnknownFields ---

fn parse_json_str(raw: &str) -> Result<Option<String>, String> {
    let raw = raw.trim();
    if raw == "null" {
        return Ok(None);
    }
    serde_json::from_str::<String>(raw)
        .map(Some)
        .map_err(|e| format!("json: cannot unmarshal into Go value of type string: {e}"))
}

fn parse_json_bool(raw: &str) -> Result<Option<bool>, String> {
    match raw.trim() {
        "null" => Ok(None),
        "true" => Ok(Some(true)),
        "false" => Ok(Some(false)),
        _ => Err("json: cannot unmarshal into Go value of type bool".to_string()),
    }
}

fn parse_json_i64(raw: &str) -> Result<Option<i64>, String> {
    let raw = raw.trim();
    if raw == "null" {
        return Ok(None);
    }
    if raw.starts_with('"') || raw.contains(['.', 'e', 'E']) {
        return Err("json: cannot unmarshal into Go value of type int".to_string());
    }
    raw.parse::<i64>()
        .map(Some)
        .map_err(|_| "json: cannot unmarshal into Go value of type int".to_string())
}

fn parse_json_u64(raw: &str) -> Result<Option<u64>, String> {
    let raw = raw.trim();
    if raw == "null" {
        return Ok(None);
    }
    if raw.starts_with('"') || raw.starts_with('-') || raw.contains(['.', 'e', 'E']) {
        return Err("json: cannot unmarshal into Go value of type uint64".to_string());
    }
    raw.parse::<u64>()
        .map(Some)
        .map_err(|_| "json: cannot unmarshal into Go value of type uint64".to_string())
}

fn parse_json_f64(raw: &str) -> Result<Option<f64>, String> {
    let raw = raw.trim();
    if raw == "null" {
        return Ok(None);
    }
    if raw.starts_with('"')
        || raw == "true"
        || raw == "false"
        || raw.starts_with('{')
        || raw.starts_with('[')
    {
        return Err("json: cannot unmarshal into Go value of type float64".to_string());
    }
    let f = raw
        .parse::<f64>()
        .map_err(|_| "json: cannot unmarshal into Go value of type float64".to_string())?;
    if !f.is_finite() {
        return Err("json: cannot unmarshal into Go value of type float64".to_string());
    }
    Ok(Some(f))
}

fn parse_json_array<T>(raw: &str, f: fn(&str) -> Result<T, String>) -> Result<Vec<T>, String> {
    let raw = raw.trim();
    if raw == "null" {
        return Ok(Vec::new());
    }
    let elems: Vec<Box<RawValue>> = serde_json::from_str(raw)
        .map_err(|_| "json: cannot unmarshal into Go value of type slice".to_string())?;
    let mut out = Vec::with_capacity(elems.len());
    for el in elems {
        out.push(f(el.get())?);
    }
    Ok(out)
}

fn parse_json_opt_str_array(raw: &str) -> Result<Option<Vec<String>>, String> {
    let raw = raw.trim();
    if raw == "null" {
        return Ok(None);
    }
    let elems: Vec<Box<RawValue>> = serde_json::from_str(raw)
        .map_err(|_| "json: cannot unmarshal into Go value of type []string".to_string())?;
    let mut out = Vec::with_capacity(elems.len());
    for el in elems {
        out.push(parse_json_str(el.get())?.unwrap_or_default());
    }
    Ok(Some(out))
}

fn parse_loaded(raw: &str) -> Result<Loaded, String> {
    let pairs =
        proto::object_pairs(raw).ok_or_else(|| "json: cannot unmarshal into Loaded".to_string())?;
    let mut m = Loaded::default();
    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "model") {
            if let Some(s) = parse_json_str(t)? {
                m.model = s;
            }
        } else if proto::equal_fold(&k, "vram_mb") {
            if let Some(n) = parse_json_i64(t)? {
                m.vram_mb = n;
            }
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }
    Ok(m)
}

fn parse_lease(raw: &str) -> Result<Lease, String> {
    let pairs =
        proto::object_pairs(raw).ok_or_else(|| "json: cannot unmarshal into Lease".to_string())?;
    let mut l = Lease {
        token: 0,
        epoch: 0,
        host: String::new(),
        gpu: String::new(),
        owner: String::new(),
        holder: String::new(),
        band: Band::Unset,
        share: 0.0,
        due_at: None,
        estimate_s: 0,
        yield_mode: String::new(),
        serves: String::new(),
        acquired_at: Ts(0),
        expires_at: Ts(0),
        model: String::new(),
        vram_mb: 0,
        state: LeaseState::Held,
        yield_by: None,
        cooperative: false,
        floor_until: None,
        scope: String::new(),
        backfill: false,
    };
    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "token") {
            if let Some(v) = parse_json_u64(t)? {
                l.token = v;
            }
        } else if proto::equal_fold(&k, "epoch") {
            if let Some(v) = parse_json_u64(t)? {
                l.epoch = v;
            }
        } else if proto::equal_fold(&k, "host") {
            if let Some(v) = parse_json_str(t)? {
                l.host = v;
            }
        } else if proto::equal_fold(&k, "gpu") {
            if let Some(v) = parse_json_str(t)? {
                l.gpu = v;
            }
        } else if proto::equal_fold(&k, "owner") {
            if let Some(v) = parse_json_str(t)? {
                l.owner = v;
            }
        } else if proto::equal_fold(&k, "holder") {
            if let Some(v) = parse_json_str(t)? {
                l.holder = v;
            }
        } else if proto::equal_fold(&k, "band") {
            if let Some(v) = parse_json_str(t)? {
                l.band = Band::parse(&v)?;
            }
        } else if proto::equal_fold(&k, "share") {
            if let Some(v) = parse_json_f64(t)? {
                l.share = v;
            }
        } else if proto::equal_fold(&k, "due_at") {
            if let Some(v) = parse_json_str(t)? {
                l.due_at = parse_rfc3339(&v)?;
            }
        } else if proto::equal_fold(&k, "estimate_s") {
            if let Some(v) = parse_json_i64(t)? {
                l.estimate_s = v;
            }
        } else if proto::equal_fold(&k, "yield") {
            if let Some(v) = parse_json_str(t)? {
                l.yield_mode = v;
            }
        } else if proto::equal_fold(&k, "serves") {
            if let Some(v) = parse_json_str(t)? {
                l.serves = v;
            }
        } else if proto::equal_fold(&k, "acquired_at") {
            if let Some(v) = parse_json_str(t)? {
                l.acquired_at = parse_rfc3339(&v)?.unwrap_or(Ts(0));
            }
        } else if proto::equal_fold(&k, "expires_at") {
            if let Some(v) = parse_json_str(t)? {
                l.expires_at = parse_rfc3339(&v)?.unwrap_or(Ts(0));
            }
        } else if proto::equal_fold(&k, "model") {
            if let Some(v) = parse_json_str(t)? {
                l.model = v;
            }
        } else if proto::equal_fold(&k, "vram_mb") {
            if let Some(v) = parse_json_i64(t)? {
                l.vram_mb = v;
            }
        } else if proto::equal_fold(&k, "state") {
            if let Some(v) = parse_json_str(t)? {
                l.state = LeaseState::parse(&v)?;
            }
        } else if proto::equal_fold(&k, "yield_by") {
            if let Some(v) = parse_json_str(t)? {
                l.yield_by = parse_rfc3339(&v)?;
            }
        } else if proto::equal_fold(&k, "cooperative") {
            if let Some(v) = parse_json_bool(t)? {
                l.cooperative = v;
            }
        } else if proto::equal_fold(&k, "floor_until") {
            if let Some(v) = parse_json_str(t)? {
                l.floor_until = parse_rfc3339(&v)?;
            }
        } else if proto::equal_fold(&k, "scope") {
            if let Some(v) = parse_json_str(t)? {
                l.scope = v;
            }
        } else if proto::equal_fold(&k, "backfill") {
            if let Some(v) = parse_json_bool(t)? {
                l.backfill = v;
            }
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }
    Ok(l)
}

fn parse_entry(raw: &str) -> Result<Entry, String> {
    let pairs =
        proto::object_pairs(raw).ok_or_else(|| "json: cannot unmarshal into Entry".to_string())?;
    let mut e = Entry {
        seq: 0,
        enqueued_at: Ts(0),
        expires_at: Ts(0),
        gpu: String::new(),
        owner: String::new(),
        holder: String::new(),
        band: Band::Unset,
        share: 0.0,
        due_at: None,
        estimate_s: 0,
        yield_mode: String::new(),
        serves: String::new(),
        model: String::new(),
        vram_mb: 0,
        reserved: false,
    };
    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "seq") {
            if let Some(v) = parse_json_u64(t)? {
                e.seq = v;
            }
        } else if proto::equal_fold(&k, "enqueued_at") {
            if let Some(v) = parse_json_str(t)? {
                e.enqueued_at = parse_rfc3339(&v)?.unwrap_or(Ts(0));
            }
        } else if proto::equal_fold(&k, "expires_at") {
            if let Some(v) = parse_json_str(t)? {
                e.expires_at = parse_rfc3339(&v)?.unwrap_or(Ts(0));
            }
        } else if proto::equal_fold(&k, "gpu") {
            if let Some(v) = parse_json_str(t)? {
                e.gpu = v;
            }
        } else if proto::equal_fold(&k, "owner") {
            if let Some(v) = parse_json_str(t)? {
                e.owner = v;
            }
        } else if proto::equal_fold(&k, "holder") {
            if let Some(v) = parse_json_str(t)? {
                e.holder = v;
            }
        } else if proto::equal_fold(&k, "band") {
            if let Some(v) = parse_json_str(t)? {
                e.band = Band::parse(&v)?;
            }
        } else if proto::equal_fold(&k, "share") {
            if let Some(v) = parse_json_f64(t)? {
                e.share = v;
            }
        } else if proto::equal_fold(&k, "due_at") {
            if let Some(v) = parse_json_str(t)? {
                e.due_at = parse_rfc3339(&v)?;
            }
        } else if proto::equal_fold(&k, "estimate_s") {
            if let Some(v) = parse_json_i64(t)? {
                e.estimate_s = v;
            }
        } else if proto::equal_fold(&k, "yield") {
            if let Some(v) = parse_json_str(t)? {
                e.yield_mode = v;
            }
        } else if proto::equal_fold(&k, "serves") {
            if let Some(v) = parse_json_str(t)? {
                e.serves = v;
            }
        } else if proto::equal_fold(&k, "model") {
            if let Some(v) = parse_json_str(t)? {
                e.model = v;
            }
        } else if proto::equal_fold(&k, "vram_mb") {
            if let Some(v) = parse_json_i64(t)? {
                e.vram_mb = v;
            }
        } else if proto::equal_fold(&k, "reserved") {
            if let Some(v) = parse_json_bool(t)? {
                e.reserved = v;
            }
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }
    Ok(e)
}

fn parse_account(raw: &str) -> Result<Account, String> {
    let pairs = proto::object_pairs(raw)
        .ok_or_else(|| "json: cannot unmarshal into Account".to_string())?;
    let mut a = Account {
        owner: String::new(),
        value: 0.0,
        seen_at: Ts(0),
    };
    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "owner") {
            if let Some(v) = parse_json_str(t)? {
                a.owner = v;
            }
        } else if proto::equal_fold(&k, "value") {
            if let Some(v) = parse_json_f64(t)? {
                a.value = v;
            }
        } else if proto::equal_fold(&k, "seen_at") {
            if let Some(v) = parse_json_str(t)? {
                a.seen_at = parse_rfc3339(&v)?.unwrap_or(Ts(0));
            }
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }
    Ok(a)
}

fn parse_card_state(raw: &str) -> Result<CardState, String> {
    let pairs = proto::object_pairs(raw)
        .ok_or_else(|| "json: cannot unmarshal into CardState".to_string())?;
    let mut cs = CardState::default();
    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "gpu") {
            if let Some(v) = parse_json_str(t)? {
                cs.gpu = v;
            }
        } else if proto::equal_fold(&k, "loaded") {
            cs.loaded = parse_json_array(t, parse_loaded)?;
        } else if proto::equal_fold(&k, "observed") {
            if let Some(v) = parse_json_bool(t)? {
                cs.observed = v;
            }
        } else if proto::equal_fold(&k, "reported") {
            cs.reported = parse_json_array(t, parse_loaded)?;
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }
    Ok(cs)
}

fn parse_model_cost(raw: &str) -> Result<ModelCost, String> {
    let pairs = proto::object_pairs(raw)
        .ok_or_else(|| "json: cannot unmarshal into ModelCost".to_string())?;
    let mut c = ModelCost {
        model: String::new(),
        seconds: 0.0,
    };
    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "model") {
            if let Some(v) = parse_json_str(t)? {
                c.model = v;
            }
        } else if proto::equal_fold(&k, "seconds") {
            if let Some(v) = parse_json_f64(t)? {
                c.seconds = v;
            }
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }
    Ok(c)
}

fn parse_run_record(raw: &str) -> Result<RunRecord, String> {
    let pairs = proto::object_pairs(raw)
        .ok_or_else(|| "json: cannot unmarshal into RunRecord".to_string())?;
    let mut r = RunRecord {
        peak_mb: 0,
        cap_mb: 0,
        end: String::new(),
        at: Ts(0),
    };
    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "peak_mb") {
            if let Some(v) = parse_json_i64(t)? {
                r.peak_mb = v;
            }
        } else if proto::equal_fold(&k, "cap_mb") {
            if let Some(v) = parse_json_i64(t)? {
                r.cap_mb = v;
            }
        } else if proto::equal_fold(&k, "end") {
            if let Some(v) = parse_json_str(t)? {
                r.end = v;
            }
        } else if proto::equal_fold(&k, "at") {
            if let Some(v) = parse_json_str(t)? {
                r.at = parse_rfc3339(&v)?.unwrap_or(Ts(0));
            }
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }
    Ok(r)
}

fn parse_kind_runs(raw: &str) -> Result<KindRuns, String> {
    let pairs = proto::object_pairs(raw)
        .ok_or_else(|| "json: cannot unmarshal into KindRuns".to_string())?;
    let mut kr = KindRuns {
        kind: String::new(),
        runs: Vec::new(),
    };
    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "kind") {
            if let Some(v) = parse_json_str(t)? {
                kr.kind = v;
            }
        } else if proto::equal_fold(&k, "runs") {
            kr.runs = parse_json_array(t, parse_run_record)?;
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }
    Ok(kr)
}

fn parse_yield_record(raw: &str) -> Result<YieldRecord, String> {
    let pairs = proto::object_pairs(raw)
        .ok_or_else(|| "json: cannot unmarshal into YieldRecord".to_string())?;
    let mut y = YieldRecord {
        at: Ts(0),
        gpu: String::new(),
        token: 0,
        owner: String::new(),
        holder: String::new(),
        band: Band::Unset,
        yield_mode: String::new(),
        held_s: 0,
        waiter_owner: String::new(),
        waiter_holder: String::new(),
        waiter_band: Band::Unset,
        rule: String::new(),
        limit_s: 0,
    };
    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "at") {
            if let Some(v) = parse_json_str(t)? {
                y.at = parse_rfc3339(&v)?.unwrap_or(Ts(0));
            }
        } else if proto::equal_fold(&k, "gpu") {
            if let Some(v) = parse_json_str(t)? {
                y.gpu = v;
            }
        } else if proto::equal_fold(&k, "token") {
            if let Some(v) = parse_json_u64(t)? {
                y.token = v;
            }
        } else if proto::equal_fold(&k, "owner") {
            if let Some(v) = parse_json_str(t)? {
                y.owner = v;
            }
        } else if proto::equal_fold(&k, "holder") {
            if let Some(v) = parse_json_str(t)? {
                y.holder = v;
            }
        } else if proto::equal_fold(&k, "band") {
            if let Some(v) = parse_json_str(t)? {
                y.band = Band::parse(&v)?;
            }
        } else if proto::equal_fold(&k, "yield") {
            if let Some(v) = parse_json_str(t)? {
                y.yield_mode = v;
            }
        } else if proto::equal_fold(&k, "held_s") {
            if let Some(v) = parse_json_i64(t)? {
                y.held_s = v;
            }
        } else if proto::equal_fold(&k, "waiter_owner") {
            if let Some(v) = parse_json_str(t)? {
                y.waiter_owner = v;
            }
        } else if proto::equal_fold(&k, "waiter_holder") {
            if let Some(v) = parse_json_str(t)? {
                y.waiter_holder = v;
            }
        } else if proto::equal_fold(&k, "waiter_band") {
            if let Some(v) = parse_json_str(t)? {
                y.waiter_band = Band::parse(&v)?;
            }
        } else if proto::equal_fold(&k, "rule") {
            if let Some(v) = parse_json_str(t)? {
                y.rule = v;
            }
        } else if proto::equal_fold(&k, "limit_s") {
            if let Some(v) = parse_json_i64(t)? {
                y.limit_s = v;
            }
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }
    Ok(y)
}

fn parse_card(raw: &str) -> Result<Card, String> {
    let pairs =
        proto::object_pairs(raw).ok_or_else(|| "json: cannot unmarshal into Card".to_string())?;
    let mut c = Card::default();
    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "host") {
            if let Some(v) = parse_json_str(t)? {
                c.host = v;
            }
        } else if proto::equal_fold(&k, "gpu") {
            if let Some(v) = parse_json_str(t)? {
                c.gpu = v;
            }
        } else if proto::equal_fold(&k, "endpoint") {
            if let Some(v) = parse_json_str(t)? {
                c.endpoint = v;
            }
        } else if proto::equal_fold(&k, "backend") {
            if let Some(v) = parse_json_str(t)? {
                c.backend = v;
            }
        } else if proto::equal_fold(&k, "vram_total_mb") {
            if let Some(v) = parse_json_i64(t)? {
                c.vram_total_mb = v;
            }
        } else if proto::equal_fold(&k, "models") {
            c.models = parse_json_opt_str_array(t)?;
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }
    Ok(c)
}

fn parse_policy_over(base: &Policy, raw: &str) -> Result<Policy, String> {
    if raw.trim() == "null" {
        return Ok(base.clone());
    }
    let pairs =
        proto::object_pairs(raw).ok_or_else(|| "json: cannot unmarshal into Policy".to_string())?;
    let mut ttl_s = dur_seconds(base.ttl_ns);
    let mut notice_s = dur_seconds(base.notice_ns);
    let mut grace_lead_s = dur_seconds(base.grace_lead_ns);
    let mut grace_scavenger_s = dur_seconds(base.grace_scavenger_ns);
    let mut grace_idle_s = dur_seconds(base.grace_idle_ns);
    let mut min_run_s = dur_seconds(base.min_run_ns);
    let mut age_full_s = dur_seconds(base.age_full_ns);
    let mut usage_half_life_s = dur_seconds(base.usage_half_life_ns);
    let mut switch_cost_s = dur_seconds(base.switch_cost_ns);
    let mut max_hold_s = dur_seconds(base.max_hold_ns);
    let mut max_declared_hold_s = dur_seconds(base.max_declared_hold_ns);
    let mut scavenger_floor_s = dur_seconds(base.scavenger_floor_ns);
    let mut scavenger_floor_window_s = dur_seconds(base.scavenger_floor_window_ns);
    let mut weight_fairshare = base.weight_fairshare;
    let mut weight_age = base.weight_age;
    let mut offered = base.offered;
    let mut remote_ceiling = base.remote_ceiling;
    let mut place_str = base.place.or_default().as_str().to_string();
    let mut min_ram_free_mb = base.min_ram_free_mb;
    let mut ram_budget_mb = base.ram_budget_mb;
    let mut ram_reserve_mb = base.ram_reserve_mb;
    let mut owners: Option<BTreeMap<String, OwnerRule>> = None;

    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "ttl_s") {
            if let Some(v) = parse_json_i64(t)? {
                ttl_s = v;
            }
        } else if proto::equal_fold(&k, "notice_s") {
            if let Some(v) = parse_json_i64(t)? {
                notice_s = v;
            }
        } else if proto::equal_fold(&k, "grace_lead_s") {
            if let Some(v) = parse_json_i64(t)? {
                grace_lead_s = v;
            }
        } else if proto::equal_fold(&k, "grace_scavenger_s") {
            if let Some(v) = parse_json_i64(t)? {
                grace_scavenger_s = v;
            }
        } else if proto::equal_fold(&k, "grace_idle_s") {
            if let Some(v) = parse_json_i64(t)? {
                grace_idle_s = v;
            }
        } else if proto::equal_fold(&k, "min_run_s") {
            if let Some(v) = parse_json_i64(t)? {
                min_run_s = v;
            }
        } else if proto::equal_fold(&k, "age_full_s") {
            if let Some(v) = parse_json_i64(t)? {
                age_full_s = v;
            }
        } else if proto::equal_fold(&k, "usage_half_life_s") {
            if let Some(v) = parse_json_i64(t)? {
                usage_half_life_s = v;
            }
        } else if proto::equal_fold(&k, "switch_cost_s") {
            if let Some(v) = parse_json_i64(t)? {
                switch_cost_s = v;
            }
        } else if proto::equal_fold(&k, "max_hold_s") {
            if let Some(v) = parse_json_i64(t)? {
                max_hold_s = v;
            }
        } else if proto::equal_fold(&k, "max_declared_hold_s") {
            if let Some(v) = parse_json_i64(t)? {
                max_declared_hold_s = v;
            }
        } else if proto::equal_fold(&k, "scavenger_floor_s") {
            if let Some(v) = parse_json_i64(t)? {
                scavenger_floor_s = v;
            }
        } else if proto::equal_fold(&k, "scavenger_floor_window_s") {
            if let Some(v) = parse_json_i64(t)? {
                scavenger_floor_window_s = v;
            }
        } else if proto::equal_fold(&k, "weight_fairshare") {
            if let Some(v) = parse_json_f64(t)? {
                weight_fairshare = v;
            }
        } else if proto::equal_fold(&k, "weight_age") {
            if let Some(v) = parse_json_f64(t)? {
                weight_age = v;
            }
        } else if proto::equal_fold(&k, "offered") {
            if let Some(v) = parse_json_bool(t)? {
                offered = v;
            }
        } else if proto::equal_fold(&k, "remote_ceiling") {
            if let Some(v) = parse_json_str(t)? {
                remote_ceiling = Band::parse(&v)?;
            }
        } else if proto::equal_fold(&k, "place") {
            if let Some(v) = parse_json_str(t)? {
                place_str = v;
            }
        } else if proto::equal_fold(&k, "min_ram_free_mb") {
            if let Some(v) = parse_json_i64(t)? {
                min_ram_free_mb = v;
            }
        } else if proto::equal_fold(&k, "ram_budget_mb") {
            if let Some(v) = parse_json_i64(t)? {
                ram_budget_mb = v;
            }
        } else if proto::equal_fold(&k, "ram_reserve_mb") {
            if let Some(v) = parse_json_i64(t)? {
                ram_reserve_mb = v;
            }
        } else if proto::equal_fold(&k, "owners") {
            if t != "null" {
                let map_pairs = proto::object_pairs(t)
                    .ok_or_else(|| "json: cannot unmarshal owners".to_string())?;
                let mut m = BTreeMap::new();
                for (ok, ov) in map_pairs {
                    if !owner_key_valid(&ok) {
                        return Err(format!(
                            "{} is not an owner or a kind of owner",
                            sys::go_quote(&ok)
                        ));
                    }
                    let op = proto::object_pairs(ov.get())
                        .ok_or_else(|| "json: cannot unmarshal owner rule".to_string())?;
                    let mut rule = OwnerRule::default();
                    for (fk, fv) in op {
                        let ft = fv.get();
                        if proto::equal_fold(&fk, "share") {
                            if let Some(v) = parse_json_f64(ft)? {
                                if v < 0.0 {
                                    return Err(format!("the share of {ok} cannot be negative"));
                                }
                                rule.share = v;
                            }
                        } else if proto::equal_fold(&fk, "ceiling") {
                            if let Some(v) = parse_json_str(ft)? {
                                if !v.is_empty() {
                                    rule.ceiling =
                                        Band::parse(&v).map_err(|e| format!("owner {ok}: {e}"))?;
                                    rule.has_ceiling = true;
                                }
                            }
                        } else if proto::equal_fold(&fk, "reach") {
                            if let Some(v) = parse_json_str(ft)? {
                                if !v.is_empty() {
                                    rule.reach =
                                        Reach::parse(&v).map_err(|e| format!("owner {ok}: {e}"))?;
                                }
                            }
                        } else {
                            return Err(format!("json: unknown field {}", sys::go_quote(&fk)));
                        }
                    }
                    m.insert(ok, rule);
                }
                owners = Some(m);
            }
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }

    for (name, v) in [
        ("ttl_s", ttl_s),
        ("notice_s", notice_s),
        ("grace_lead_s", grace_lead_s),
        ("grace_scavenger_s", grace_scavenger_s),
        ("grace_idle_s", grace_idle_s),
        ("min_run_s", min_run_s),
        ("age_full_s", age_full_s),
        ("usage_half_life_s", usage_half_life_s),
        ("switch_cost_s", switch_cost_s),
        ("max_hold_s", max_hold_s),
        ("max_declared_hold_s", max_declared_hold_s),
        ("scavenger_floor_s", scavenger_floor_s),
        ("scavenger_floor_window_s", scavenger_floor_window_s),
        ("min_ram_free_mb", min_ram_free_mb),
        ("ram_budget_mb", ram_budget_mb),
        ("ram_reserve_mb", ram_reserve_mb),
    ] {
        if v < 0 {
            return Err(format!("{name} cannot be negative"));
        }
    }
    if weight_fairshare < 0.0 || weight_age < 0.0 {
        return Err("a weight cannot be negative".to_string());
    }
    let place = Reach::parse(&place_str).map_err(|e| format!("place: {e}"))?;
    if place == Reach::Device {
        return Err(
            "place is the class this machine has toward its peers: house, rented or cloud, never device"
                .to_string(),
        );
    }
    let secs = |n: i64| n as i128 * NS_PER_SEC;
    Ok(Policy {
        ttl_ns: secs(ttl_s),
        notice_ns: secs(notice_s),
        grace_lead_ns: secs(grace_lead_s),
        grace_scavenger_ns: secs(grace_scavenger_s),
        grace_idle_ns: secs(grace_idle_s),
        min_run_ns: secs(min_run_s),
        age_full_ns: secs(age_full_s),
        usage_half_life_ns: secs(usage_half_life_s),
        switch_cost_ns: secs(switch_cost_s),
        max_hold_ns: secs(max_hold_s),
        max_declared_hold_ns: secs(max_declared_hold_s),
        scavenger_floor_ns: secs(scavenger_floor_s),
        scavenger_floor_window_ns: secs(scavenger_floor_window_s),
        weight_fairshare,
        weight_age,
        offered,
        remote_ceiling,
        place,
        min_ram_free_mb,
        ram_budget_mb,
        ram_reserve_mb,
        owners: owners.unwrap_or_else(|| base.owners.clone()),
    })
}

fn parse_config_reply(raw: &[u8]) -> Result<(Policy, Vec<Card>), String> {
    let text = std::str::from_utf8(raw).map_err(|e| e.to_string())?;
    let pairs = proto::object_pairs(text)
        .ok_or_else(|| "json: cannot unmarshal into ConfigReply".to_string())?;
    let mut policy = Policy::default();
    let mut cards: Vec<Card> = Vec::new();
    for (k, rv) in pairs {
        let t = rv.get();
        if proto::equal_fold(&k, "mode") {
            let _ = parse_json_str(t)?;
        } else if proto::equal_fold(&k, "policy") {
            policy = parse_policy_over(&policy, t)?;
        } else if proto::equal_fold(&k, "cards") {
            cards = parse_json_array(t, parse_card)?;
        } else {
            return Err(format!("json: unknown field {}", sys::go_quote(&k)));
        }
    }
    Ok((policy, cards))
}

// --- Request parameter decoders ---

#[derive(Default)]
struct ClaimReq {
    holder: String,
    gpu: String,
    model: String,
    band: String,
    vram_mb: i64,
    estimate_s: i64,
    due_in_s: f64,
    yield_mode: String,
    serves: String,
    operator: bool,
    reach: String,
    remote: bool,
}

impl ClaimReq {
    fn from_request(r: &Request) -> Result<ClaimReq, String> {
        let mut req = ClaimReq::default();
        for (k, rv) in &r.params {
            if k == "id" || k == "cmd" {
                continue;
            }
            let t = rv.get();
            if proto::equal_fold(k, "holder") {
                if let Some(v) = parse_json_str(t)? {
                    req.holder = v;
                }
            } else if proto::equal_fold(k, "gpu") {
                if let Some(v) = parse_json_str(t)? {
                    req.gpu = v;
                }
            } else if proto::equal_fold(k, "model") {
                if let Some(v) = parse_json_str(t)? {
                    req.model = v;
                }
            } else if proto::equal_fold(k, "band") {
                if let Some(v) = parse_json_str(t)? {
                    req.band = v;
                }
            } else if proto::equal_fold(k, "vram_mb") {
                if let Some(v) = parse_json_i64(t)? {
                    req.vram_mb = v;
                }
            } else if proto::equal_fold(k, "estimate_s") {
                if let Some(v) = parse_json_i64(t)? {
                    req.estimate_s = v;
                }
            } else if proto::equal_fold(k, "due_in_s") {
                if let Some(v) = parse_json_f64(t)? {
                    req.due_in_s = v;
                }
            } else if proto::equal_fold(k, "yield") {
                if let Some(v) = parse_json_str(t)? {
                    req.yield_mode = v;
                }
            } else if proto::equal_fold(k, "serves") {
                if let Some(v) = parse_json_str(t)? {
                    req.serves = v;
                }
            } else if proto::equal_fold(k, "operator") {
                if let Some(v) = parse_json_bool(t)? {
                    req.operator = v;
                }
            } else if proto::equal_fold(k, "reach") {
                if let Some(v) = parse_json_str(t)? {
                    req.reach = v;
                }
            } else if proto::equal_fold(k, "remote") {
                if let Some(v) = parse_json_bool(t)? {
                    req.remote = v;
                }
            } else {
                return Err(format!("json: unknown field {}", sys::go_quote(k)));
            }
        }
        Ok(req)
    }

    fn to_claim(&self, owner: String) -> Result<Claim, String> {
        let mut c = Claim {
            owner,
            holder: self.holder.clone(),
            gpu: self.gpu.clone(),
            model: self.model.clone(),
            operator: self.operator,
            band: Band::Unset,
            vram_mb: self.vram_mb,
            estimate_s: self.estimate_s,
            due_in_ns: (self.due_in_s * NS_PER_SEC as f64) as i128,
            yield_mode: self.yield_mode.clone(),
            serves: self.serves.clone(),
            reach: Reach::Unset,
        };
        if !self.band.is_empty() {
            c.band = Band::parse(&self.band)?;
        }
        if !self.reach.is_empty() {
            c.reach = Reach::parse(&self.reach)?;
        }
        Ok(c)
    }
}

#[derive(Default)]
struct RenewReq {
    token: u64,
    load_s: f64,
}

impl RenewReq {
    fn from_request(r: &Request) -> Result<RenewReq, String> {
        let mut req = RenewReq::default();
        for (k, rv) in &r.params {
            if k == "id" || k == "cmd" {
                continue;
            }
            let t = rv.get();
            if proto::equal_fold(k, "token") {
                if let Some(v) = parse_json_u64(t)? {
                    req.token = v;
                }
            } else if proto::equal_fold(k, "load_s") {
                if let Some(v) = parse_json_f64(t)? {
                    req.load_s = v;
                }
            } else {
                return Err(format!("json: unknown field {}", sys::go_quote(k)));
            }
        }
        Ok(req)
    }
}

#[derive(Default)]
struct RunWire {
    kind: String,
    peak_mb: i64,
    end: String,
}

#[derive(Default)]
struct ReleaseReq {
    token: u64,
    run: Option<RunWire>,
}

impl ReleaseReq {
    fn from_request(r: &Request) -> Result<ReleaseReq, String> {
        let mut req = ReleaseReq::default();
        for (k, rv) in &r.params {
            if k == "id" || k == "cmd" {
                continue;
            }
            let t = rv.get();
            if proto::equal_fold(k, "token") {
                if let Some(v) = parse_json_u64(t)? {
                    req.token = v;
                }
            } else if proto::equal_fold(k, "run") {
                if t != "null" {
                    let pairs = proto::object_pairs(t)
                        .ok_or_else(|| "json: cannot unmarshal into RunWire".to_string())?;
                    let mut w = RunWire::default();
                    for (fk, fv) in pairs {
                        let ft = fv.get();
                        if proto::equal_fold(&fk, "kind") {
                            if let Some(v) = parse_json_str(ft)? {
                                w.kind = v;
                            }
                        } else if proto::equal_fold(&fk, "peak_mb") {
                            if let Some(v) = parse_json_i64(ft)? {
                                w.peak_mb = v;
                            }
                        } else if proto::equal_fold(&fk, "end") {
                            if let Some(v) = parse_json_str(ft)? {
                                w.end = v;
                            }
                        } else {
                            return Err(format!("json: unknown field {}", sys::go_quote(&fk)));
                        }
                    }
                    req.run = Some(w);
                }
            } else {
                return Err(format!("json: unknown field {}", sys::go_quote(k)));
            }
        }
        Ok(req)
    }
}

#[derive(Default)]
struct GrantReq {
    kind: String,
    fallback_mb: i64,
}

impl GrantReq {
    fn from_request(r: &Request) -> Result<GrantReq, String> {
        let mut req = GrantReq::default();
        for (k, rv) in &r.params {
            if k == "id" || k == "cmd" {
                continue;
            }
            let t = rv.get();
            if proto::equal_fold(k, "kind") {
                if let Some(v) = parse_json_str(t)? {
                    req.kind = v;
                }
            } else if proto::equal_fold(k, "fallback_mb") {
                if let Some(v) = parse_json_i64(t)? {
                    req.fallback_mb = v;
                }
            } else {
                return Err(format!("json: unknown field {}", sys::go_quote(k)));
            }
        }
        Ok(req)
    }
}

#[derive(Default)]
struct ScopeJoinReq {
    token: u64,
}

impl ScopeJoinReq {
    fn from_request(r: &Request) -> Result<ScopeJoinReq, String> {
        let mut req = ScopeJoinReq::default();
        for (k, rv) in &r.params {
            if k == "id" || k == "cmd" {
                continue;
            }
            let t = rv.get();
            if proto::equal_fold(k, "token") {
                if let Some(v) = parse_json_u64(t)? {
                    req.token = v;
                }
            } else {
                return Err(format!("json: unknown field {}", sys::go_quote(k)));
            }
        }
        Ok(req)
    }
}

fn check_no_params(r: &Request, verb: &str) -> Option<Response> {
    for k in r.params.keys() {
        if k == "id" || k == "cmd" {
            continue;
        }
        return Some(allot_bad(
            r,
            verb,
            &format!("json: unknown field {}", sys::go_quote(k)),
        ));
    }
    None
}

fn allot_bad(r: &Request, verb: &str, err: &str) -> Response {
    proto::err_resp(&r.id, proto::ERR_BAD_REQUEST, &format!("{verb}: {err}"))
}

// --- OS / external helpers ---

/// Reads MemAvailable from /proc/meminfo in MiB. Returns None when missing or
/// unreadable so the remote guard fails closed.
fn ram_free_mb(path: &str) -> Option<i64> {
    let f = fs::File::open(path).ok()?;
    let reader = BufReader::new(f);
    for line in reader.lines().map_while(Result::ok) {
        if let Some(rest) = line.strip_prefix("MemAvailable:") {
            let fields: Vec<&str> = rest.split_whitespace().collect();
            if fields.len() != 2 || fields[1] != "kB" {
                return None;
            }
            let kb: i64 = fields[0].parse().ok()?;
            if kb < 0 {
                return None;
            }
            return Some(kb / 1024);
        }
    }
    None
}

fn daisugi_bin() -> String {
    std::env::var("COPPICE_DAISUGI_BIN")
        .ok()
        .filter(|b| !b.is_empty())
        .unwrap_or_else(|| "daisugi".to_string())
}

fn run_daisugi_config(neutral_dir: &Path) -> Result<(Policy, Vec<Card>), String> {
    fs::DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(neutral_dir)
        .map_err(|e| e.to_string())?;
    let bin = daisugi_bin();
    let mut cmd = Command::new(&bin);
    cmd.args(["allotment", "config", "--json"])
        .current_dir(neutral_dir)
        .stdin(Stdio::null())
        .stderr(Stdio::null())
        .stdout(Stdio::piped());
    // SAFETY: setpgid is async-signal-safe.
    unsafe {
        cmd.pre_exec(|| {
            libc::setpgid(0, 0);
            Ok(())
        });
    }
    let mut child = cmd
        .spawn()
        .map_err(|e| format!("daisugi allotment config did not answer ({e})"))?;
    let (tx, rx) = mpsc::channel::<Vec<u8>>();
    let mut source = child.stdout.take().expect("stdout is piped");
    thread::spawn(move || {
        let mut buf = Vec::new();
        let _ = (&mut source).take(READ_CAP).read_to_end(&mut buf);
        let _ = tx.send(buf);
    });
    let start = Instant::now();
    let status = loop {
        match child.try_wait() {
            Ok(Some(st)) => break Ok(st),
            Ok(None) if start.elapsed() < ALLOT_CONFIG_TIMEOUT => {
                thread::sleep(Duration::from_millis(5));
            }
            Ok(None) => {
                // SAFETY: killing the process group we created.
                unsafe { libc::kill(-(child.id() as i32), libc::SIGKILL) };
                let _ = child.kill();
                let _ = child.wait();
                break Err("signal: killed".to_string());
            }
            Err(e) => break Err(e.to_string()),
        }
    };
    let out = rx
        .recv_timeout(Duration::from_millis(200))
        .unwrap_or_default();
    match status {
        Ok(st) if st.success() => {}
        Ok(st) => {
            return Err(format!("daisugi allotment config did not answer ({st})"));
        }
        Err(e) => {
            return Err(format!("daisugi allotment config did not answer ({e})"));
        }
    }
    parse_config_reply(&out)
        .map_err(|e| format!("daisugi allotment config gave a reply this server cannot read ({e})"))
}

/// Reads GET /api/ps from an HTTP Ollama endpoint within ALLOT_OBSERVE_TIMEOUT.
fn ollama_resident(endpoint: &str) -> Option<Vec<Loaded>> {
    let trimmed = endpoint.trim();
    let rest = trimmed.strip_prefix("http://")?;
    let (host_port, raw_path) = match rest.find('/') {
        Some(i) => (&rest[..i], &rest[i..]),
        None => (rest, ""),
    };
    let host_port = host_port.split(['?', '#']).next().unwrap_or("");
    if host_port.is_empty() {
        return None;
    }
    let dial_addr = if host_port.contains(':') && !host_port.ends_with(']') {
        host_port.to_string()
    } else {
        format!("{host_port}:80")
    };
    let base = raw_path
        .split(['?', '#'])
        .next()
        .unwrap_or("")
        .trim_end_matches('/');
    let base = base
        .strip_suffix("/v1")
        .unwrap_or(base)
        .trim_end_matches('/');
    let path = format!("{base}/api/ps");

    let deadline = Instant::now() + ALLOT_OBSERVE_TIMEOUT;
    let addrs: Vec<_> = dial_addr.to_socket_addrs().ok()?.collect();
    let mut stream = None;
    for sa in addrs {
        let left = deadline.checked_duration_since(Instant::now())?;
        if let Ok(s) = TcpStream::connect_timeout(&sa, left) {
            stream = Some(s);
            break;
        }
    }
    let mut stream = stream?;
    let left = deadline.checked_duration_since(Instant::now())?;
    let _ = stream.set_read_timeout(Some(left));
    let _ = stream.set_write_timeout(Some(left));
    let req = format!("GET {path} HTTP/1.1\r\nHost: {host_port}\r\nConnection: close\r\n\r\n");
    stream.write_all(req.as_bytes()).ok()?;
    let mut raw = Vec::new();
    (&mut stream).take(READ_CAP).read_to_end(&mut raw).ok()?;
    let sep = raw.windows(4).position(|w| w == b"\r\n\r\n")?;
    let head = std::str::from_utf8(&raw[..sep]).ok()?;
    let first = head.lines().next()?;
    let code = first.split_whitespace().nth(1)?;
    if code != "200" {
        return None;
    }
    let body_raw = &raw[sep + 4..];
    let body = if head.lines().any(|l| {
        l.to_ascii_lowercase().starts_with("transfer-encoding:")
            && l.to_ascii_lowercase().contains("chunked")
    }) {
        decode_chunked(body_raw)?
    } else {
        body_raw.to_vec()
    };
    let v: Value = serde_json::from_slice(&body).ok()?;
    let models = v.get("models")?.as_array()?;
    let mut loaded = Vec::new();
    for m in models {
        let name = m
            .get("name")
            .and_then(|x| x.as_str())
            .filter(|s| !s.is_empty())
            .or_else(|| m.get("model").and_then(|x| x.as_str()))
            .unwrap_or("");
        if name.is_empty() {
            continue;
        }
        let size_vram = m.get("size_vram").and_then(|x| x.as_i64()).unwrap_or(0);
        loaded.push(Loaded {
            model: name.to_string(),
            vram_mb: size_vram / (1 << 20),
        });
    }
    sort_loaded(&mut loaded);
    Some(loaded)
}

fn decode_chunked(mut b: &[u8]) -> Option<Vec<u8>> {
    let mut out = Vec::new();
    loop {
        let pos = b.windows(2).position(|w| w == b"\r\n")?;
        let line = std::str::from_utf8(&b[..pos]).ok()?.trim();
        let hex = line.split(';').next().unwrap_or("").trim();
        let len = usize::from_str_radix(hex, 16).ok()?;
        b = &b[pos + 2..];
        if len == 0 {
            return Some(out);
        }
        if b.len() < len + 2 {
            return None;
        }
        out.extend_from_slice(&b[..len]);
        b = &b[len + 2..];
    }
}

fn stop_scope_unit(unit: String) {
    let _ = Command::new("/usr/bin/busctl")
        .args([
            "--user",
            "call",
            "org.freedesktop.systemd1",
            "/org/freedesktop/systemd1",
            "org.freedesktop.systemd1.Manager",
            "StopUnit",
            "ss",
            &unit,
            "fail",
        ])
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .status();
}

fn is_allot_scope_unit(unit: &str) -> bool {
    let Some(rest) = unit.strip_prefix("allot-") else {
        return false;
    };
    let Some(body) = rest.strip_suffix(".scope") else {
        return false;
    };
    let Some((a, b)) = body.split_once('-') else {
        return false;
    };
    !a.is_empty()
        && !b.is_empty()
        && a.bytes().all(|c| c.is_ascii_digit())
        && b.bytes().all(|c| c.is_ascii_digit())
}

fn end_orphan_scopes() {
    let Ok(out) = Command::new("/usr/bin/systemctl")
        .args([
            "--user",
            "list-units",
            "--type=scope",
            "--all",
            "--plain",
            "--no-legend",
            "allot-*.scope",
        ])
        .stdin(Stdio::null())
        .stderr(Stdio::null())
        .output()
    else {
        return;
    };
    if !out.status.success() {
        return;
    }
    let text = String::from_utf8_lossy(&out.stdout);
    for line in text.lines() {
        if let Some(unit) = line.split_whitespace().next() {
            if is_allot_scope_unit(unit) {
                let u = unit.to_string();
                thread::spawn(move || stop_scope_unit(u));
            }
        }
    }
}

// --- Driver ---

/// State of the allotment driver, guarded by the Server's mutex.
pub struct AllotDriver {
    started: bool,
    arbiter: bool,
    state: State,
    file_note: String,
    policy_note: String,
    dirty: bool,
    last_save: Option<Ts>,
    notify: bool,
    at: Ts,
    policy_at: Ts,
    observed_at: BTreeMap<String, Ts>,
    stop: Arc<(Mutex<bool>, Condvar)>,
    ticker: Option<thread::JoinHandle<()>>,
}

impl Default for AllotDriver {
    fn default() -> Self {
        Self::new()
    }
}

impl AllotDriver {
    pub fn new() -> Self {
        let now = Ts::now();
        AllotDriver {
            started: false,
            arbiter: false,
            state: State::new(Policy::default(), Vec::new()),
            file_note: String::new(),
            policy_note: String::new(),
            dirty: false,
            last_save: None,
            notify: false,
            at: now,
            policy_at: now,
            observed_at: BTreeMap::new(),
            stop: Arc::new((Mutex::new(false), Condvar::new())),
            ticker: None,
        }
    }

    fn card(&self, gpu: &str) -> Option<Card> {
        self.state.cards.iter().find(|c| c.gpu == gpu).cloned()
    }
}

fn allot_owner(c: &Client, remote: bool) -> String {
    let (name, from) = c.who();
    if remote {
        if name.is_empty() || from == "pane" || from == "plugin" {
            return "token:operator".to_string();
        }
        return format!("token:{name}");
    }
    if from == "pane" || from == "plugin" {
        if owner_valid(&name) {
            return name;
        }
        return "pane:unnamed".to_string();
    }
    if name.is_empty() {
        return "local".to_string();
    }
    format!("local:{name}")
}

impl Server {
    /// Registers the eight allotment verbs.
    pub(super) fn register_allotment_commands(self: &Arc<Server>) {
        let _ = self.handle(
            "allotment.claim",
            Arc::new(|s, c, r| s.handle_allot_claim(c, r)),
        );
        let _ = self.handle(
            "allotment.renew",
            Arc::new(|s, c, r| s.handle_allot_renew(c, r)),
        );
        let _ = self.handle(
            "allotment.release",
            Arc::new(|s, c, r| s.handle_allot_release(c, r)),
        );
        let _ = self.handle(
            "allotment.status",
            Arc::new(|s, c, r| s.handle_allot_status(c, r)),
        );
        let _ = self.handle(
            "allotment.grant",
            Arc::new(|s, c, r| s.handle_allot_grant(c, r)),
        );
        let _ = self.handle(
            "allotment.grants",
            Arc::new(|s, c, r| s.handle_allot_grants(c, r)),
        );
        let _ = self.handle(
            "allotment.ads",
            Arc::new(|s, c, r| s.handle_allot_ads(c, r)),
        );
        let _ = self.handle("scope.join", Arc::new(|s, c, r| s.handle_scope_join(c, r)));
    }

    /// Stops the allotment ticker thread and flushes a dirty ledger before
    /// the data dir shuts.
    pub(super) fn allot_close(&self) {
        let (stop, handle) = {
            let mut d = self.allot.lock().unwrap_or_else(|e| e.into_inner());
            (d.stop.clone(), d.ticker.take())
        };
        {
            let (m, cv) = &*stop;
            *m.lock().unwrap_or_else(|e| e.into_inner()) = true;
            cv.notify_all();
        }
        if let Some(h) = handle {
            let _ = h.join();
        }
        let mut d = self.allot.lock().unwrap_or_else(|e| e.into_inner());
        self.allot_save(&mut d);
    }

    fn allot_start(&self, d: &mut AllotDriver) -> bool {
        if d.started {
            return d.arbiter;
        }
        d.started = true;
        d.arbiter = self.holds_start_lock();
        if !d.arbiter {
            return false;
        }
        let now = Ts::now();
        d.policy_at = now;
        let (policy, cards) = match run_daisugi_config(&self.neutral_dir()) {
            Ok((p, c)) => (p, c),
            Err(e) => {
                d.policy_note = format!(
                    "the arbiter runs the default policy with no card: {e}. Check the allotment section with: daisugi allotment config"
                );
                (Policy::default(), Vec::new())
            }
        };
        d.state = State::new(policy.clone(), cards.clone());
        let path = self.cfg.data_dir.join(ALLOT_LEDGER_FILE);
        if let Ok(raw) = fs::read(&path) {
            match State::load_snapshot(&raw, policy, cards) {
                Ok(loaded) => d.state = loaded,
                Err(lerr) => {
                    let aside =
                        PathBuf::from(format!("{}.bad-{}", path.display(), Ts::now().unix_secs()));
                    let mut moved = false;
                    self.write_data(|| {
                        moved = fs::rename(&path, &aside).is_ok();
                    });
                    let mut note = format!(
                        "the ledger file could not be read and the ledger started empty: {lerr}."
                    );
                    if moved {
                        if let Some(base) = aside.file_name().and_then(|s| s.to_str()) {
                            note.push_str(" The file is kept as ");
                            note.push_str(base);
                            note.push('.');
                        }
                    }
                    d.file_note = note;
                    end_orphan_scopes();
                }
            }
        }
        self.allot_step(d, Event::ArbiterStart);
        let weak = self.me.clone();
        let stop = d.stop.clone();
        d.ticker = Some(thread::spawn(move || {
            let (m, cv) = &*stop;
            loop {
                {
                    let g = m.lock().unwrap_or_else(|e| e.into_inner());
                    if *g {
                        return;
                    }
                    let (g, _) = cv
                        .wait_timeout(g, ALLOT_TICK_EVERY)
                        .unwrap_or_else(|e| e.into_inner());
                    if *g {
                        return;
                    }
                }
                let Some(s) = weak.upgrade() else {
                    return;
                };
                if s.is_closed() {
                    return;
                }
                let ev = {
                    let mut d = s.allot.lock().unwrap_or_else(|e| e.into_inner());
                    s.allot_tick(&mut d);
                    s.allot_after(&mut d)
                };
                if let Some(v) = ev {
                    s.broadcast("allotment", "", &v);
                }
            }
        }));
        true
    }

    fn allot_tick(&self, d: &mut AllotDriver) {
        if Ts::now().sub_ns(d.policy_at) >= ALLOT_POLICY_EVERY.as_nanos() as i128 {
            self.allot_reload(d);
        }
        if d.state.leases.is_empty() && d.state.queue.is_empty() {
            return;
        }
        if !d.state.queue.is_empty() {
            self.allot_observe(d);
        }
        self.allot_step(d, Event::Tick);
    }

    fn allot_reload(&self, d: &mut AllotDriver) {
        d.policy_at = Ts::now();
        match run_daisugi_config(&self.neutral_dir()) {
            Ok((policy, cards)) => {
                d.policy_note.clear();
                let next = d.state.with_policy(policy, cards);
                for unit in scopes_ended(&d.state, &next) {
                    thread::spawn(move || stop_scope_unit(unit));
                }
                d.state = next;
                d.notify = true;
            }
            Err(e) => {
                d.policy_note = format!(
                    "the arbiter keeps the policy it has: {e}. Check the allotment section with: daisugi allotment config"
                );
            }
        }
    }

    fn allot_observe(&self, d: &mut AllotDriver) {
        let now = Ts::now();
        let (ram_free_mb, ram_known) = match ram_free_mb(MEMINFO_PATH) {
            Some(mb) => (mb, true),
            None => (0, false),
        };
        let cards = d.state.cards.clone();
        let mut fresh = false;
        for card in cards {
            if let Some(&at) = d.observed_at.get(&card.gpu) {
                if now.sub_ns(at) < ALLOT_OBSERVE_EVERY.as_nanos() as i128 {
                    continue;
                }
            }
            d.observed_at.insert(card.gpu.clone(), now);
            let (loaded, loaded_known) = if card.backend == "ollama" && !card.endpoint.is_empty() {
                match ollama_resident(&card.endpoint) {
                    Some(l) => (l, true),
                    None => (Vec::new(), false),
                }
            } else {
                (Vec::new(), false)
            };
            self.allot_step(
                d,
                Event::Observe {
                    gpu: card.gpu,
                    loaded,
                    loaded_known,
                    ram_free_mb,
                    ram_known,
                },
            );
            fresh = true;
        }
        if !fresh {
            self.allot_step(
                d,
                Event::Observe {
                    gpu: String::new(),
                    loaded: Vec::new(),
                    loaded_known: false,
                    ram_free_mb,
                    ram_known,
                },
            );
        }
    }

    fn allot_step(&self, d: &mut AllotDriver, ev: Event) -> Vec<Effect> {
        d.at = Ts::now();
        let (next, fx) = step(&d.state, ev, d.at);
        for unit in scopes_ended(&d.state, &next) {
            thread::spawn(move || stop_scope_unit(unit));
        }
        d.state = next;
        for f in &fx {
            match f {
                Effect::Persist => d.dirty = true,
                Effect::Notify => d.notify = true,
                Effect::Yield | Effect::Revoke => {}
                _ => {}
            }
        }
        fx
    }

    fn allot_save(&self, d: &mut AllotDriver) {
        if !d.dirty {
            return;
        }
        let raw = d.state.snapshot_bytes();
        let path = self.cfg.data_dir.join(ALLOT_LEDGER_FILE);
        let tmp = PathBuf::from(format!("{}.tmp", path.display()));
        let mut ok = false;
        let ran = self.write_data(|| {
            let wrote = OpenOptions::new()
                .write(true)
                .create(true)
                .truncate(true)
                .mode(0o600)
                .open(&tmp)
                .and_then(|mut f| f.write_all(&raw))
                .is_ok();
            if wrote {
                if fs::rename(&tmp, &path).is_ok() {
                    ok = true;
                } else {
                    let _ = fs::remove_file(&tmp);
                }
            }
        });
        if ran && ok {
            d.dirty = false;
            d.last_save = Some(Ts::now());
        }
    }

    fn allot_status_value(&self, d: &AllotDriver) -> Value {
        let mut notes = Vec::new();
        if !d.policy_note.is_empty() {
            notes.push(d.policy_note.clone());
        }
        if !d.file_note.is_empty() {
            notes.push(d.file_note.clone());
        }
        d.state.status_value(d.at, None, &notes)
    }

    fn allot_after(&self, d: &mut AllotDriver) -> Option<Value> {
        if !d.arbiter {
            return None;
        }
        let now = Ts::now();
        let save_due = d
            .last_save
            .map(|t| now.sub_ns(t) >= ALLOT_SAVE_EVERY.as_nanos() as i128)
            .unwrap_or(true);
        if d.dirty && save_due {
            self.allot_save(d);
        }
        if d.notify {
            d.notify = false;
            let status = self.allot_status_value(d);
            return Some(gojson::obj(vec![
                ("event", json!("allotment")),
                ("status", status),
            ]));
        }
        None
    }

    fn allot_look(&self, d: &mut AllotDriver) {
        self.allot_observe(d);
        self.allot_step(d, Event::Tick);
    }

    fn allot_owner_at_keyboard(&self) -> bool {
        for c in self.clients() {
            if c.dead() {
                continue;
            }
            let attached = !c
                .st
                .lock()
                .unwrap_or_else(|e| e.into_inner())
                .attached
                .is_empty();
            if !attached {
                continue;
            }
            let (name, from) = c.who();
            if !name.is_empty() && from != "pane" && from != "plugin" {
                return true;
            }
        }
        false
    }

    fn handle_allot_claim(self: &Arc<Server>, c: &Arc<Client>, r: &Request) -> Response {
        let req = match ClaimReq::from_request(r) {
            Ok(v) => v,
            Err(e) => return allot_bad(r, "allotment.claim", &e),
        };
        let (resp, bcast) = {
            let mut d = self.allot.lock().unwrap_or_else(|e| e.into_inner());
            if !self.allot_start(&mut d) {
                let res = gojson::obj(vec![
                    ("refused", not_arbiter_refusal().to_value()),
                    ("granted", json!(false)),
                    ("now", json!(Ts::now().to_rfc3339())),
                ]);
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, res), b)
            } else {
                match req.to_claim(allot_owner(c, req.remote)) {
                    Err(e) => {
                        let b = self.allot_after(&mut d);
                        (allot_bad(r, "allotment.claim", &e), b)
                    }
                    Ok(claim) => {
                        self.allot_observe(&mut d);
                        let fx = self.allot_step(&mut d, Event::Claim(claim.clone()));
                        let now = d.at;
                        let mut refused: Option<Refusal> = None;
                        let mut granted = false;
                        let mut lease_val: Option<Value> = None;
                        let mut queued_val: Option<Value> = None;
                        let mut retry_in_s: i64 = 0;
                        let mut notes: Vec<String> = Vec::new();
                        let mut gpu = String::new();
                        let mut bad_err: Option<String> = None;

                        for f in fx {
                            match f {
                                Effect::Refuse { code, message } => {
                                    if code == CODE_BAD_CLAIM || code == CODE_NO_SUCH_CARD {
                                        bad_err = Some(message);
                                        break;
                                    }
                                    refused = Some(Refusal {
                                        code: code.to_string(),
                                        message,
                                    });
                                }
                                Effect::Lower(note) => notes.push(note),
                                Effect::Grant(l) => {
                                    if l.owner == claim.owner && l.holder == claim.holder {
                                        granted = true;
                                        gpu = l.gpu.clone();
                                        lease_val = Some(l.to_reply_value(&d.state.policy, now));
                                    }
                                }
                                Effect::Queue { entry } => {
                                    gpu = entry.gpu.clone();
                                    if let Some(card) = d.state.card(&gpu) {
                                        for q in d.state.card_queue_statuses(card, now) {
                                            if q.entry.seq == entry.seq {
                                                queued_val = Some(q.to_value());
                                            }
                                        }
                                    }
                                    retry_in_s =
                                        dur_seconds(d.state.policy.wait_every_ns(entry.band));
                                }
                                _ => {}
                            }
                        }
                        let b = self.allot_after(&mut d);
                        if let Some(msg) = bad_err {
                            (
                                proto::err_resp(
                                    &r.id,
                                    proto::ERR_BAD_REQUEST,
                                    &format!("allotment.claim: {msg}"),
                                ),
                                b,
                            )
                        } else {
                            let mut fields = Vec::new();
                            if let Some(ref_v) = refused {
                                fields.push(("refused", ref_v.to_value()));
                            }
                            fields.push(("granted", json!(granted)));
                            if let Some(lv) = lease_val {
                                fields.push(("lease", lv));
                            }
                            if let Some(qv) = queued_val {
                                fields.push(("queued", qv));
                            }
                            if retry_in_s != 0 {
                                fields.push(("retry_in_s", json!(retry_in_s)));
                            }
                            if !notes.is_empty() {
                                fields.push(("notes", json!(notes)));
                            }
                            if let Some(card) = d.card(&gpu) {
                                fields.push(("card", card.to_value()));
                                let (loaded, source) = d.state.resident(&gpu);
                                if !loaded.is_empty() {
                                    fields.push((
                                        "resident",
                                        Value::Array(loaded.iter().map(|m| m.to_value()).collect()),
                                    ));
                                }
                                if !source.is_empty() {
                                    fields.push(("resident_source", json!(source)));
                                }
                                let unleased = d.state.unleased(&gpu);
                                if !unleased.is_empty() {
                                    fields.push((
                                        "unleased",
                                        Value::Array(
                                            unleased.iter().map(|m| m.to_value()).collect(),
                                        ),
                                    ));
                                }
                            }
                            fields.push(("now", json!(now.to_rfc3339())));
                            (proto::ok_resp(&r.id, gojson::obj(fields)), b)
                        }
                    }
                }
            }
        };
        if let Some(ev) = bcast {
            self.broadcast("allotment", "", &ev);
        }
        resp
    }

    fn handle_allot_renew(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        let req = match RenewReq::from_request(r) {
            Ok(v) => v,
            Err(e) => return allot_bad(r, "allotment.renew", &e),
        };
        if req.token == 0 {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "allotment.renew needs the token of the lease.",
            );
        }
        let (resp, bcast) = {
            let mut d = self.allot.lock().unwrap_or_else(|e| e.into_inner());
            if !self.allot_start(&mut d) {
                let res = gojson::obj(vec![
                    ("refused", not_arbiter_refusal().to_value()),
                    ("now", json!(Ts::now().to_rfc3339())),
                ]);
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, res), b)
            } else {
                let (ram_free_mb, ram_known) = match ram_free_mb(MEMINFO_PATH) {
                    Some(mb) => (mb, true),
                    None => (0, false),
                };
                self.allot_step(
                    &mut d,
                    Event::Observe {
                        gpu: String::new(),
                        loaded: Vec::new(),
                        loaded_known: false,
                        ram_free_mb,
                        ram_known,
                    },
                );
                let fx = self.allot_step(
                    &mut d,
                    Event::Renew {
                        token: req.token,
                        load_s: req.load_s,
                    },
                );
                let now = d.at;
                let mut refused: Option<Refusal> = None;
                let mut lease_val: Option<Value> = None;
                for f in fx {
                    match f {
                        Effect::Renewed(l) => {
                            lease_val = Some(l.to_reply_value(&d.state.policy, now));
                        }
                        Effect::LeaseLost(tok) => {
                            refused = Some(Refusal {
                                code: CODE_LEASE_LOST.to_string(),
                                message: format!(
                                    "lease {tok} is gone: it ran out, or it was revoked. Stop, and claim again."
                                ),
                            });
                        }
                        _ => {}
                    }
                }
                let mut fields = Vec::new();
                if let Some(ref_v) = refused {
                    fields.push(("refused", ref_v.to_value()));
                }
                if let Some(lv) = lease_val {
                    fields.push(("lease", lv));
                }
                fields.push(("now", json!(now.to_rfc3339())));
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, gojson::obj(fields)), b)
            }
        };
        if let Some(ev) = bcast {
            self.broadcast("allotment", "", &ev);
        }
        resp
    }

    fn handle_allot_release(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        let req = match ReleaseReq::from_request(r) {
            Ok(v) => v,
            Err(e) => return allot_bad(r, "allotment.release", &e),
        };
        if req.token == 0 {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "allotment.release needs the token of the lease.",
            );
        }
        let run = match req.run {
            Some(w) => match parse_run_end(&w.end) {
                Ok(end) => Some(RunReport {
                    kind: w.kind,
                    peak_mb: w.peak_mb,
                    end,
                }),
                Err(e) => return allot_bad(r, "allotment.release", &e),
            },
            None => None,
        };
        let (resp, bcast) = {
            let mut d = self.allot.lock().unwrap_or_else(|e| e.into_inner());
            if !self.allot_start(&mut d) {
                let res = gojson::obj(vec![
                    ("refused", not_arbiter_refusal().to_value()),
                    ("unload", json!(false)),
                    ("now", json!(Ts::now().to_rfc3339())),
                ]);
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, res), b)
            } else {
                self.allot_observe(&mut d);
                let fx = self.allot_step(
                    &mut d,
                    Event::Release {
                        token: req.token,
                        run,
                    },
                );
                let mut unload = false;
                let mut model = String::new();
                let mut endpoint = String::new();
                let mut backend = String::new();
                for f in fx {
                    if let Effect::Unload { gpu, model: m } = f {
                        unload = true;
                        model = m;
                        if let Some(card) = d.card(&gpu) {
                            endpoint = card.endpoint;
                            backend = card.backend;
                        }
                    }
                }
                let mut fields = vec![("unload", json!(unload))];
                if !model.is_empty() {
                    fields.push(("model", json!(model)));
                }
                if !endpoint.is_empty() {
                    fields.push(("endpoint", json!(endpoint)));
                }
                if !backend.is_empty() {
                    fields.push(("backend", json!(backend)));
                }
                fields.push(("now", json!(d.at.to_rfc3339())));
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, gojson::obj(fields)), b)
            }
        };
        if let Some(ev) = bcast {
            self.broadcast("allotment", "", &ev);
        }
        resp
    }

    fn handle_allot_status(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        if let Some(bad) = check_no_params(r, "allotment.status") {
            return bad;
        }
        let (resp, bcast) = {
            let mut d = self.allot.lock().unwrap_or_else(|e| e.into_inner());
            if !self.allot_start(&mut d) {
                let empty = State::new(Policy::default(), Vec::new());
                let res = empty.status_value(Ts::now(), Some(&not_arbiter_refusal()), &[]);
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, res), b)
            } else {
                self.allot_look(&mut d);
                let res = self.allot_status_value(&d);
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, res), b)
            }
        };
        if let Some(ev) = bcast {
            self.broadcast("allotment", "", &ev);
        }
        resp
    }

    fn handle_allot_grant(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        let req = match GrantReq::from_request(r) {
            Ok(v) => v,
            Err(e) => return allot_bad(r, "allotment.grant", &e),
        };
        if req.kind.is_empty() || req.fallback_mb <= 0 {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "allotment.grant needs a kind and a fallback_mb above 0.",
            );
        }
        let (resp, bcast) = {
            let mut d = self.allot.lock().unwrap_or_else(|e| e.into_inner());
            if !self.allot_start(&mut d) {
                let res = gojson::obj(vec![
                    ("refused", not_arbiter_refusal().to_value()),
                    ("mb", json!(0)),
                    ("runs", json!(0)),
                    ("now", json!(Ts::now().to_rfc3339())),
                ]);
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, res), b)
            } else {
                let (mb, runs) = d.state.learned_grant_mb(&req.kind, req.fallback_mb);
                let res = gojson::obj(vec![
                    ("mb", json!(mb)),
                    ("runs", json!(runs)),
                    ("now", json!(Ts::now().to_rfc3339())),
                ]);
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, res), b)
            }
        };
        if let Some(ev) = bcast {
            self.broadcast("allotment", "", &ev);
        }
        resp
    }

    fn handle_allot_grants(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        if let Some(bad) = check_no_params(r, "allotment.grants") {
            return bad;
        }
        let (resp, bcast) = {
            let mut d = self.allot.lock().unwrap_or_else(|e| e.into_inner());
            if !self.allot_start(&mut d) {
                let res = gojson::obj(vec![
                    ("refused", not_arbiter_refusal().to_value()),
                    ("kinds", Value::Array(Vec::new())),
                    ("now", json!(Ts::now().to_rfc3339())),
                ]);
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, res), b)
            } else {
                let kinds: Vec<Value> =
                    d.state.kind_grants().iter().map(|g| g.to_value()).collect();
                let res = gojson::obj(vec![
                    ("kinds", Value::Array(kinds)),
                    ("now", json!(Ts::now().to_rfc3339())),
                ]);
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, res), b)
            }
        };
        if let Some(ev) = bcast {
            self.broadcast("allotment", "", &ev);
        }
        resp
    }

    fn handle_allot_ads(self: &Arc<Server>, _c: &Arc<Client>, r: &Request) -> Response {
        if let Some(bad) = check_no_params(r, "allotment.ads") {
            return bad;
        }
        let here = self.allot_owner_at_keyboard();
        let (resp, bcast) = {
            let mut d = self.allot.lock().unwrap_or_else(|e| e.into_inner());
            if !self.allot_start(&mut d) {
                let res = gojson::obj(vec![
                    ("refused", not_arbiter_refusal().to_value()),
                    ("ads", Value::Array(Vec::new())),
                    ("now", json!(Ts::now().to_rfc3339())),
                ]);
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, res), b)
            } else {
                self.allot_look(&mut d);
                let ads = d.state.ads_values(here);
                let res = gojson::obj(vec![
                    ("ads", Value::Array(ads)),
                    ("now", json!(d.at.to_rfc3339())),
                ]);
                let b = self.allot_after(&mut d);
                (proto::ok_resp(&r.id, res), b)
            }
        };
        if let Some(ev) = bcast {
            self.broadcast("allotment", "", &ev);
        }
        resp
    }

    fn handle_scope_join(self: &Arc<Server>, c: &Arc<Client>, r: &Request) -> Response {
        let req = match ScopeJoinReq::from_request(r) {
            Ok(v) => v,
            Err(e) => return allot_bad(r, "scope.join", &e),
        };
        let _ = req.token;
        let (is_pane, pane_id) = {
            let st = c.st.lock().unwrap_or_else(|e| e.into_inner());
            (st.facts.pane, st.facts.pane_id.clone())
        };
        if !is_pane || pane_id.is_empty() {
            return proto::err_resp(
                &r.id,
                proto::ERR_UNAUTHORIZED,
                "scope.join: only a pane the server can name may join a scope",
            );
        }
        proto::err_resp(
            &r.id,
            proto::ERR_UNAUTHORIZED,
            "scope.join: the server cannot name your process",
        )
    }
}
