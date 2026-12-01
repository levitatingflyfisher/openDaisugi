//! `opendaisugi.auto_tend`: which model the background tend
//! may use, the environment a local run pins, and the stop a run that kept
//! nothing leaves for the next run.
//!
//! A local model only: the one `auto_tend_model` names, else the one
//! `daisugi tiers setup` qualified, else a recorded self-hosted host. Paid
//! Claude only after the person's explicit yes (`auto_tend_paid`).

use super::config::Config;
use super::tendcmd::DEFAULT_MODEL;
use crate::warden::pyjson::{loads, Value};

/// The model a paid run uses, the distiller's own default.
pub const PAID_MODEL: &str = DEFAULT_MODEL;

/// The state file of the stop.
pub const STATE_FILE: &str = ".auto-tend-state.json";

/// The model a background tend runs on, and where that choice came from.
#[derive(Debug, Clone, PartialEq)]
pub struct TendModel {
    pub model: String,
    pub base_url: Option<String>,
    pub local: bool,
    pub source: String,
}

/// What a tend kept.
#[derive(Debug, Clone, Copy, PartialEq)]
pub struct Outcome {
    pub created: usize,
    pub updated: usize,
    pub skipped: usize,
}

/// An Ollama model, or an OpenAI-wire model on a named host. Anything else
/// (an Anthropic model, or the OpenAI wire with no host, which is the paid
/// service) is not local.
fn is_local(model: &str, base_url: Option<&str>) -> bool {
    if model.starts_with("ollama/") || model.starts_with("ollama_chat/") {
        return true;
    }
    model.starts_with("openai/") && base_url.is_some_and(|b| !b.is_empty())
}

/// `local_tier1.json`'s model and base URL, or None when it is absent,
/// unreadable or names no model.
fn tier1(data_dir: &str) -> Option<(String, Option<String>)> {
    let text = std::fs::read_to_string(format!("{data_dir}/local_tier1.json")).ok()?;
    let v = loads(&text).ok()?;
    let o = v.as_obj()?;
    let model = o.value("model").as_str()?.trim();
    if model.is_empty() {
        return None;
    }
    let base = match o.value("base_url") {
        Value::Str(s) if !s.is_empty() => Some(s.clone()),
        _ => None,
    };
    Some((model.to_string(), base))
}

/// `auto_tend.tend_model`: the model the background tend may use, or None:
/// then it waits.
pub fn tend_model(cfg: &Config, data_dir: &str) -> Option<TendModel> {
    let mut cands: Vec<(String, Option<String>, &str)> = vec![];
    if let Some(m) = cfg.auto_tend_model.as_deref().map(str::trim).filter(|m| !m.is_empty()) {
        cands.push((m.to_string(), cfg.llm_base_url.clone(), "auto_tend_model"));
    }
    if let Some((m, b)) = tier1(data_dir) {
        cands.push((m, b, "tiers setup"));
    }
    if let (Some(m), Some(k)) = (cfg.llm_host_model.as_deref(), cfg.llm_host_kind.as_deref()) {
        if !m.is_empty() && (k == "ollama" || k == "openai") {
            cands.push((format!("{k}/{m}"), cfg.llm_base_url.clone(), "llm host"));
        }
    }
    for (model, base, source) in cands {
        let local = is_local(&model, base.as_deref());
        if local || cfg.auto_tend_paid {
            return Some(TendModel { model, base_url: base, local, source: source.into() });
        }
    }
    if cfg.auto_tend_paid {
        return Some(TendModel { model: PAID_MODEL.into(), base_url: None, local: false, source: "paid".into() });
    }
    None
}

/// `auto_tend.model_env`: what a run on `choice` sets for itself. A local
/// model pins the HTTP backend, and its host, so nothing auto-detects
/// Claude Code.
pub fn model_env(choice: &TendModel) -> Vec<(String, String)> {
    if !choice.local {
        return vec![];
    }
    let mut env = vec![("OPENDAISUGI_LLM_BACKEND".to_string(), "api".to_string())];
    if let Some(b) = choice.base_url.as_deref().filter(|b| !b.is_empty()) {
        let key = if choice.model.starts_with("openai/") { "OPENAI_API_BASE" } else { "OLLAMA_API_BASE" };
        env.push((key.to_string(), b.to_string()));
        if key == "OPENAI_API_BASE" {
            // The address is the config's, so the environment's own key,
            // which nobody named for it, does not go along.
            env.push(("OPENAI_API_KEY".to_string(), String::new()));
        }
    }
    env
}

/// The trace count a run that kept nothing saw, or None.
pub fn kept_nothing_at(data_dir: &str) -> Option<i128> {
    let text = std::fs::read_to_string(format!("{data_dir}/{STATE_FILE}")).ok()?;
    let v = loads(&text).ok()?;
    match v.as_obj()?.value("kept_nothing_at") {
        Value::Int(n) => n.parse().ok(),
        _ => None,
    }
}

/// `auto_tend.record_outcome`: `{"kept_nothing_at": N}` after a run that
/// kept nothing, else `{}`.
pub fn record_outcome(data_dir: &str, traces: usize, kept: usize) -> std::io::Result<()> {
    let state = if kept == 0 { format!("{{\"kept_nothing_at\": {traces}}}\n") } else { "{}\n".to_string() };
    std::fs::create_dir_all(data_dir)?;
    std::fs::write(format!("{data_dir}/{STATE_FILE}"), state)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn dir(tag: &str) -> String {
        let d = std::env::temp_dir().join(format!("daisugi-autotend-{tag}-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&d);
        std::fs::create_dir_all(&d).unwrap();
        d.to_str().unwrap().to_string()
    }

    fn consented() -> Config {
        Config { auto_tend: Some(true), ..Config::default() }
    }

    fn tm(model: &str, base: Option<&str>, local: bool, source: &str) -> TendModel {
        TendModel { model: model.into(), base_url: base.map(String::from), local, source: source.into() }
    }

    #[test]
    fn no_local_model_and_no_paid_yes_is_no_model() {
        assert_eq!(tend_model(&consented(), &dir("none")), None);
    }

    #[test]
    fn the_tiers_setup_model_is_the_local_model() {
        let d = dir("tier1");
        std::fs::write(
            format!("{d}/local_tier1.json"),
            r#"{"model": "ollama/qwen3:4b", "base_url": "http://127.0.0.1:11434", "host_kind": "ollama"}"#,
        )
        .unwrap();
        assert_eq!(
            tend_model(&consented(), &d),
            Some(tm("ollama/qwen3:4b", Some("http://127.0.0.1:11434"), true, "tiers setup"))
        );
    }

    #[test]
    fn a_recorded_ollama_host_is_a_local_model() {
        let cfg = Config {
            llm_base_url: Some("http://10.0.0.5:11434".into()),
            llm_host_kind: Some("ollama".into()),
            llm_host_model: Some("qwen3:8b".into()),
            ..consented()
        };
        assert_eq!(tend_model(&cfg, &dir("host")), Some(tm("ollama/qwen3:8b", Some("http://10.0.0.5:11434"), true, "llm host")));
    }

    #[test]
    fn an_anthropic_host_is_not_local() {
        let cfg = Config {
            llm_base_url: Some("http://x".into()),
            llm_host_kind: Some("anthropic".into()),
            llm_host_model: Some("m".into()),
            ..consented()
        };
        assert_eq!(tend_model(&cfg, &dir("anth")), None);
    }

    #[test]
    fn a_paid_tier1_model_needs_the_paid_yes() {
        let d = dir("paidt1");
        std::fs::write(
            format!("{d}/local_tier1.json"),
            r#"{"model": "anthropic/claude-haiku-4-5", "base_url": null, "host_kind": "anthropic"}"#,
        )
        .unwrap();
        assert_eq!(tend_model(&consented(), &d), None);
        let got = tend_model(&Config { auto_tend_paid: true, ..consented() }, &d).unwrap();
        assert!(!got.local);
    }

    #[test]
    fn the_named_model_comes_first() {
        let d = dir("named");
        std::fs::write(format!("{d}/local_tier1.json"), r#"{"model": "ollama/a", "host_kind": "ollama"}"#).unwrap();
        let cfg = Config { auto_tend_model: Some("ollama/b".into()), ..consented() };
        assert_eq!(tend_model(&cfg, &d), Some(tm("ollama/b", None, true, "auto_tend_model")));
    }

    #[test]
    fn an_openai_wire_is_local_only_with_a_base_url() {
        let d = dir("openai");
        let cfg = Config { auto_tend_model: Some("openai/m".into()), ..consented() };
        assert_eq!(tend_model(&cfg, &d), None);
        let cfg = Config { llm_base_url: Some("http://127.0.0.1:8080/v1".into()), ..cfg };
        assert_eq!(tend_model(&cfg, &d), Some(tm("openai/m", Some("http://127.0.0.1:8080/v1"), true, "auto_tend_model")));
    }

    #[test]
    fn paid_yes_with_no_local_model_is_the_default_paid_model() {
        let cfg = Config { auto_tend_paid: true, ..consented() };
        assert_eq!(tend_model(&cfg, &dir("paid")), Some(tm(PAID_MODEL, None, false, "paid")));
    }

    #[test]
    fn a_local_run_pins_its_backend_and_its_host() {
        let s = |v: &[(&str, &str)]| v.iter().map(|(a, b)| (a.to_string(), b.to_string())).collect::<Vec<_>>();
        assert_eq!(
            model_env(&tm("ollama/q", Some("http://h:11434"), true, "x")),
            s(&[("OPENDAISUGI_LLM_BACKEND", "api"), ("OLLAMA_API_BASE", "http://h:11434")])
        );
        assert_eq!(
            model_env(&tm("openai/m", Some("http://h:8080/v1"), true, "x")),
            s(&[("OPENDAISUGI_LLM_BACKEND", "api"), ("OPENAI_API_BASE", "http://h:8080/v1"), ("OPENAI_API_KEY", "")])
        );
        assert!(model_env(&tm("anthropic/x", None, false, "paid")).is_empty());
    }

    #[test]
    fn the_stop_is_recorded_and_cleared() {
        let d = dir("state");
        assert_eq!(kept_nothing_at(&d), None);
        record_outcome(&d, 4, 0).unwrap();
        assert_eq!(std::fs::read_to_string(format!("{d}/{STATE_FILE}")).unwrap(), "{\"kept_nothing_at\": 4}\n");
        assert_eq!(kept_nothing_at(&d), Some(4));
        record_outcome(&d, 5, 1).unwrap();
        assert_eq!(std::fs::read_to_string(format!("{d}/{STATE_FILE}")).unwrap(), "{}\n");
        assert_eq!(kept_nothing_at(&d), None);
    }
}
