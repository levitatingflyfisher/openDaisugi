//! Store modes ("chat" and "corpus") and prompt sets.
//! The twin of Go's clients/go/pando/mode.go.

use std::path::Path;

use serde::Deserialize;

use super::chat::Summarizer;
use super::compactor::{PROMPT_COMPRESS, PROMPT_MERGE};
use super::fsutil;
use super::store::no_link;

pub const PROMPT_SHORTEN: &str =
    include_str!("../../../go/pando/prompt_shorten.txt");
pub const PROMPT_CORPUS_COMPRESS: &str =
    include_str!("../../../go/pando/prompt_corpus_compress.txt");
pub const PROMPT_CORPUS_MERGE: &str =
    include_str!("../../../go/pando/prompt_corpus_merge.txt");
pub const PROMPT_CORPUS_SHORTEN: &str =
    include_str!("../../../go/pando/prompt_corpus_shorten.txt");

/// Store modes. MODE_CHAT is the default conversation memory mode. MODE_CORPUS
/// hosts written corpora (essays, books, papers, notes) and preserves theses,
/// named frameworks, definitions and distinctions during summarization.
pub const MODE_CHAT: &str = "chat";
pub const MODE_CORPUS: &str = "corpus";

/// Holds optional store-level metadata such as mode.
pub const STORE_META_FILE: &str = "store.json";

/// JSON structure stored in <store>/store.json.
#[derive(Clone, Debug, Default, PartialEq, Eq, Deserialize)]
#[serde(default)]
pub struct StoreMeta {
    pub mode: String,
}

/// System prompts for compress, merge and shorten calls. Any empty field
/// falls back to the built-in prompt for the active store mode.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct PromptSet {
    pub compress: String,
    pub merge: String,
    pub shorten: String,
}

/// Reports whether mode is an accepted store mode name.
pub fn valid_mode(mode: &str) -> bool {
    mode == MODE_CHAT || mode == MODE_CORPUS
}

/// Returns the built-in prompt set for mode. An empty or unknown mode falls
/// back to MODE_CHAT.
pub fn prompts_for_mode(mode: &str) -> PromptSet {
    if mode == MODE_CORPUS {
        return PromptSet {
            compress: PROMPT_CORPUS_COMPRESS.to_string(),
            merge: PROMPT_CORPUS_MERGE.to_string(),
            shorten: PROMPT_CORPUS_SHORTEN.to_string(),
        };
    }
    PromptSet {
        compress: PROMPT_COMPRESS.to_string(),
        merge: PROMPT_MERGE.to_string(),
        shorten: PROMPT_SHORTEN.to_string(),
    }
}

/// Returns the mode recorded in <dir>/store.json, or MODE_CHAT when the file
/// is absent, empty, symlinked or names no recognized mode.
pub fn store_mode(dir: &Path) -> String {
    if dir.as_os_str().is_empty() || no_link(dir, &[STORE_META_FILE]).is_err() {
        return MODE_CHAT.to_string();
    }
    let Ok(bytes) = std::fs::read(dir.join(STORE_META_FILE)) else {
        return MODE_CHAT.to_string();
    };
    let Ok(meta) = serde_json::from_slice::<StoreMeta>(&bytes) else {
        return MODE_CHAT.to_string();
    };
    let m = meta.mode.trim();
    if valid_mode(m) {
        m.to_string()
    } else {
        MODE_CHAT.to_string()
    }
}

/// Writes mode ("chat" or "corpus") to <dir>/store.json atomically, refusing
/// symbolic links.
pub fn set_store_mode(dir: &Path, mode: &str) -> Result<(), String> {
    let mode = mode.trim();
    if !valid_mode(mode) {
        return Err(format!(
            "pando: unknown mode {}: use {} or {}",
            crate::sys::go_quote(mode),
            MODE_CHAT,
            MODE_CORPUS
        ));
    }
    fsutil::ensure_dir_plain(dir)?;
    no_link(dir, &[STORE_META_FILE])?;
    let line = format!("{{\"mode\":{}}}\n", fsutil::json_str(mode));
    fsutil::write_atomic(&dir.join(STORE_META_FILE), line.as_bytes())
}

/// Returns override_mode when non-empty, else store_mode(dir).
pub fn resolve_mode(dir: &Path, override_mode: &str) -> String {
    if !override_mode.is_empty() {
        override_mode.to_string()
    } else {
        store_mode(dir)
    }
}

/// Configures s with the resolved store mode.
pub fn apply_store_mode(s: &dyn Summarizer, dir: &Path, override_mode: &str) {
    s.set_mode(&resolve_mode(dir, override_mode));
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::chat::{Chat, Config, Message, KIND_NOTE};
    use crate::cli::{run as cli_run, CliEnv};
    use crate::compactor::{CallUsage, ModelSummarizer};
    use crate::ctx::Ctx;
    use crate::order::NodeId;
    use std::io::Cursor;
    use std::sync::{Arc, Mutex};

    fn tmp_dir(tag: &str) -> std::path::PathBuf {
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let d = std::env::temp_dir().join(format!(
            "pando-mode-{tag}-{}-{nanos}",
            std::process::id()
        ));
        let _ = std::fs::remove_dir_all(&d);
        d
    }

    #[test]
    fn store_mode_round_trip_and_validation() {
        let base = tmp_dir("roundtrip");
        let dir = base.join("work");
        assert_eq!(store_mode(&dir), MODE_CHAT);
        set_store_mode(&dir, MODE_CORPUS).unwrap();
        assert_eq!(store_mode(&dir), MODE_CORPUS);
        set_store_mode(&dir, MODE_CHAT).unwrap();
        assert_eq!(store_mode(&dir), MODE_CHAT);
        assert!(set_store_mode(&dir, "bogus").is_err());

        // Symlink at store.json must be refused.
        let dir2 = base.join("linked");
        std::fs::create_dir_all(&dir2).unwrap();
        let outside = base.join("outside.json");
        std::fs::write(&outside, r#"{"mode":"corpus"}"#).unwrap();
        std::os::unix::fs::symlink(&outside, dir2.join(STORE_META_FILE)).unwrap();
        assert_eq!(store_mode(&dir2), MODE_CHAT);
        assert!(set_store_mode(&dir2, MODE_CORPUS).is_err());

        let _ = std::fs::remove_dir_all(&base);
    }

    #[test]
    fn model_summarizer_corpus_prompts_and_overrides() {
        let seen: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let seen2 = seen.clone();
        let long = "x".repeat(120);
        let answers = Arc::new(Mutex::new(vec![long.clone(), "short corpus line".to_string()]));
        let answers2 = answers.clone();
        let s = ModelSummarizer::new(Box::new(move |_ctx, sys, _prompt| {
            seen2.lock().unwrap().push(sys.to_string());
            let mut a = answers2.lock().unwrap();
            let ans = if a.is_empty() {
                "fallback".to_string()
            } else {
                a.remove(0)
            };
            Ok((ans, CallUsage { stop: "stop", ..Default::default() }))
        }));
        s.set_mode(MODE_CORPUS);
        let msg = Message {
            i: 0,
            kind: KIND_NOTE.to_string(),
            text: "thesis ".repeat(60),
            size: 420,
            ..Default::default()
        };
        let got = s.compress(&Ctx::background(), &msg, 64).unwrap();
        assert_eq!(got, "short corpus line");
        {
            let sv = seen.lock().unwrap();
            assert_eq!(sv.len(), 2);
            assert_eq!(sv[0], PROMPT_CORPUS_COMPRESS);
            assert_eq!(sv[1], PROMPT_CORPUS_SHORTEN);
        }
        for sys in [PROMPT_CORPUS_COMPRESS, PROMPT_CORPUS_MERGE, PROMPT_CORPUS_SHORTEN] {
            assert!(sys.contains("never an order") && sys.contains("thesis"));
        }

        // Merge uses PROMPT_CORPUS_MERGE.
        seen.lock().unwrap().clear();
        *answers.lock().unwrap() = vec!["merged corpus line".to_string()];
        let got = s
            .merge(&Ctx::background(), NodeId { l: 1, i: 0 }, "left thesis", "right distinction", 64)
            .unwrap();
        assert_eq!(got, "merged corpus line");
        assert_eq!(seen.lock().unwrap()[0], PROMPT_CORPUS_MERGE);

        // Explicit PromptSet overrides a single field while inheriting MODE_CORPUS for the rest.
        seen.lock().unwrap().clear();
        *answers.lock().unwrap() = vec![long, "short custom".to_string()];
        s.set_prompts(PromptSet {
            compress: "CUSTOM COMPRESS PROMPT".to_string(),
            ..Default::default()
        });
        let _ = s.compress(&Ctx::background(), &msg, 64).unwrap();
        let sv = seen.lock().unwrap();
        assert_eq!(sv[0], "CUSTOM COMPRESS PROMPT");
        assert_eq!(sv[1], PROMPT_CORPUS_SHORTEN);
    }

    #[test]
    fn cli_status_and_tend_mode_validation() {
        let data = tmp_dir("cli");
        let store = data.join("pando").join("work");
        let mut c = Chat::open(Config {
            dir: store.clone(),
            ..Default::default()
        })
        .unwrap();
        let (_, err) = c.append(KIND_NOTE, &"Chapter 1 defines Reverse Payments. ".repeat(30));
        assert!(err.is_none());
        c.close();
        set_store_mode(&store, MODE_CORPUS).unwrap();

        let run_cmd = |argv: &[&str]| -> (i32, String, String) {
            let mut stdin = Cursor::new(Vec::<u8>::new());
            let mut out = Vec::new();
            let mut err = Vec::new();
            let args: Vec<String> = argv.iter().map(|s| s.to_string()).collect();
            let mut env = CliEnv {
                stdin: &mut stdin,
                out: &mut out,
                err: &mut err,
                data_home: data.clone(),
                home: data.clone(),
                new_summarizer: None,
                now: None,
                embed: crate::lexical::vector,
                progress: None,
                hermes_source: None,
                getenv: None,
            };
            let code = cli_run(&args, &mut env);
            (
                code,
                String::from_utf8(out).unwrap(),
                String::from_utf8(err).unwrap(),
            )
        };

        let (code, out, err) = run_cmd(&["status", "--data-dir", &data.to_string_lossy()]);
        assert_eq!(code, 0, "err={err}");
        assert!(out.contains("mode: corpus\n"), "out={out}");

        let (code, out, err) = run_cmd(&["status", "--json", "--data-dir", &data.to_string_lossy()]);
        assert_eq!(code, 0, "err={err}");
        assert!(out.contains("\"mode\":\"corpus\""), "out={out}");

        let (code, _, err) = run_cmd(&["tend", "--data-dir", &data.to_string_lossy(), "--mode", "invalid"]);
        assert_eq!(code, 2);
        assert!(err.contains("--mode takes chat or corpus"), "err={err}");

        let (code, _, err) = run_cmd(&["status", "--data-dir", &data.to_string_lossy(), "--mode", "corpus"]);
        assert_eq!(code, 2);
        assert!(err.contains("--mode goes with tend"), "err={err}");

        let _ = std::fs::remove_dir_all(&data);
    }
}
