//! Standing-rule command proposals (`warden.pending`, `warden.approve`),
//! matching Go's `internal/server/warden_proposals.go`.

use std::sync::Arc;

use serde::Deserialize;
use serde_json::{json, Value};

use crate::gojson;
use crate::proto::{self, Request, Response};

use super::{Client, Server};

pub const PHONE_ONLY_APPROVAL: &str = "a refused call is allowed only from the owner's phone: tap Allow on its card. No command on the box approves.";
pub const WARDEN_PROPOSAL_REFUSAL: &str =
    "only the owner allows a refused call. A pane's refusal is its proposal.";

#[derive(Deserialize)]
struct CommandProposal {
    id: String,
    kind: String,
    #[serde(rename = "toolName", default)]
    tool_name: String,
    #[serde(default)]
    cwd: String,
    #[serde(rename = "sessionId", default)]
    session_id: String,
    #[serde(default)]
    pane: Option<String>,
    #[serde(default)]
    detail: String,
    #[serde(default)]
    rule: String,
    #[serde(rename = "expiresAt", default)]
    expires_at: f64,
}

fn valid_proposal_id(id: &str) -> bool {
    let Some(hex) = id.strip_prefix("cmd-") else {
        return false;
    };
    hex.len() == 16 && hex.bytes().all(|b| matches!(b, b'0'..=b'9' | b'a'..=b'f'))
}

fn token_named(c: &Arc<Client>) -> bool {
    let st = c.st.lock().unwrap_or_else(|e| e.into_inner());
    st.name_from == "token" && !st.name.is_empty()
}

fn read_proposals(root: &std::path::Path, now: f64) -> Vec<CommandProposal> {
    let dir = root.join("proposals");
    let Ok(rd) = std::fs::read_dir(&dir) else {
        return Vec::new();
    };
    let mut names: Vec<String> = rd
        .flatten()
        .filter_map(|e| {
            let n = e.file_name().to_string_lossy().into_owned();
            let id = n.strip_suffix(".json")?;
            valid_proposal_id(id).then(|| id.to_string())
        })
        .collect();
    names.sort();
    let mut out = Vec::new();
    for id in names {
        let p = dir.join(format!("{id}.json"));
        let Ok(raw) = std::fs::read(&p) else {
            continue;
        };
        if raw.len() > (64 << 10) {
            continue;
        }
        let Ok(prop) = serde_json::from_slice::<CommandProposal>(&raw) else {
            continue;
        };
        if prop.kind == "command" && prop.id == id && prop.expires_at > now {
            out.push(prop);
        }
    }
    out
}

impl Server {
    pub(super) fn register_warden_proposal_commands(self: &Arc<Server>) {
        let _ = self.handle(
            "warden.pending",
            Arc::new(|s, c, r| s.handle_warden_pending(c, r)),
        );
        let _ = self.handle(
            "warden.approve",
            Arc::new(|s, c, r| s.handle_warden_approve(c, r)),
        );
    }

    fn handle_warden_pending(&self, c: &Arc<Client>, r: &Request) -> Response {
        if c.role().no_allow || token_named(c) {
            return proto::err_resp(&r.id, proto::ERR_UNAUTHORIZED, WARDEN_PROPOSAL_REFUSAL);
        }
        let root = self.warden_root();
        let cards: Vec<Value> = read_proposals(&root, Server::now_seconds())
            .into_iter()
            .map(|p| {
                gojson::map(vec![
                    ("id", json!(p.id)),
                    ("tool", json!(p.tool_name)),
                    ("cwd", json!(p.cwd)),
                    ("session", json!(p.session_id)),
                    ("pane", json!(p.pane.unwrap_or_default())),
                    ("detail", json!(p.detail)),
                    ("rule", json!(p.rule)),
                    ("expires_at", gojson::float(p.expires_at)),
                ])
            })
            .collect();
        proto::ok_resp(&r.id, gojson::map(vec![("proposals", Value::Array(cards))]))
    }

    fn handle_warden_approve(&self, c: &Arc<Client>, r: &Request) -> Response {
        if c.role().no_allow || token_named(c) {
            return proto::err_resp(&r.id, proto::ERR_UNAUTHORIZED, WARDEN_PROPOSAL_REFUSAL);
        }
        // Only the phone server's in-process connection may approve.
        let phone = {
            let st = c.st.lock().unwrap_or_else(|e| e.into_inner());
            st.facts.is_self && !st.facts.pane && !st.facts.unknown && st.facts.plugin.is_empty()
        };
        if !phone {
            return proto::err_resp(&r.id, proto::ERR_UNAUTHORIZED, PHONE_ONLY_APPROVAL);
        }
        let id = r.s("proposal");
        if !valid_proposal_id(&id) {
            return proto::err_resp(
                &r.id,
                proto::ERR_BAD_REQUEST,
                "warden.approve needs proposal: the cmd- id on the card.",
            );
        }
        proto::err_resp(&r.id, proto::ERR_BAD_REQUEST, &format!("no proposal {id}"))
    }
}
