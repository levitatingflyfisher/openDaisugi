//! secret_rule.py: no agent reads a .env file, a key file or a
//! password store. The warden refuses a call that names one as a path it
//! touches, before any envelope check, in every mode: a file-read tool's
//! path, or a shell line's parsed words (and the value after = in an option
//! such as --env-file=.env) and read redirects, read from the line with the
//! data it writes cut out.

use super::frames::frame;
use super::pystr::py_split;
use super::record::Record;
use super::{catch, Runner, R};
use crate::interpreter_parse::shlex_split;

/// `secret_rule.SECRET_REFUSAL`.
pub const SECRET_REFUSAL: &str = "this is a secret file. An agent never reads one. Ask the owner.";

const KEY_NAMES: &[&str] = &["id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_ecdsa_sk", "id_ed25519_sk"];
const ENV_KEPT: &[&str] = &[".example", ".sample", ".template", ".dist"];
const SECRET_PARTS: &[&str] = &[".gnupg", ".password-store"];

/// `secret_rule.names_secret`: a path names a secret file by its parts.
pub fn names_secret(path: &str) -> bool {
    let parts: Vec<&str> = path.split('/').filter(|p| !p.is_empty()).collect();
    let Some(name) = parts.last().copied() else {
        return false;
    };
    if name == ".env" || (name.starts_with(".env.") && !ENV_KEPT.iter().any(|k| name.ends_with(k))) {
        return true;
    }
    if KEY_NAMES.contains(&name) {
        return true;
    }
    if name.ends_with(".key") && name.chars().count() > 4 {
        return true;
    }
    parts.iter().any(|p| SECRET_PARTS.contains(p))
}

/// `secret_rule._word_names_secret`.
fn word_names_secret(w: &str) -> bool {
    if names_secret(w) {
        return true;
    }
    match w.split_once('=') {
        Some((_, v)) if w.starts_with('-') => names_secret(v),
        _ => false,
    }
}

impl Runner {
    /// `secret_rule.secret_file_hit`: a call reads a secret file. Any error
    /// is a hit.
    pub fn secret_file_hit(&self, rec: Option<&Record>) -> R<bool> {
        let _f = frame();
        match catch(self.secret_file_body(rec))? {
            Ok(h) => Ok(h),
            Err(_) => Ok(true),
        }
    }

    fn secret_file_body(&self, rec: Option<&Record>) -> R<bool> {
        let Some(rec) = rec else {
            return Ok(false);
        };
        match rec.step_type.as_str() {
            "file_read" => return Ok(names_secret(&rec.path)),
            "shell" => {}
            _ => return Ok(false),
        }
        let command = rec.command.as_str();
        let line = self.read_line(command)?;
        if line.ok {
            if line.commands.iter().any(|c| c.words.iter().any(|w| word_names_secret(&w.text))) {
                return Ok(true);
            }
        } else {
            let words = match shlex_split(command) {
                Ok(w) => w,
                Err(_) => py_split(command).into_iter().map(String::from).collect(),
            };
            if words.iter().any(|w| word_names_secret(w)) {
                return Ok(true);
            }
        }
        let d = self.decompose(command)?;
        Ok(d.ok && d.reads.iter().any(|p| names_secret(p)))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_secret_is_named_by_its_parts() {
        for p in [".env", "/w/.env.local", "id_ed25519", "~/.ssh/id_rsa", "server.key", "/h/.gnupg/x", ".password-store/a.gpg"] {
            assert!(names_secret(p), "{p}");
        }
        for p in ["", "/", ".env.example", "a/.env.dist", "id_ed25519.pub", ".key", "keys.txt", "/w/env"] {
            assert!(!names_secret(p), "{p}");
        }
        assert!(word_names_secret("--env-file=.env"));
        assert!(!word_names_secret("x=.env"));
    }
}
