//! `daisugi hook record`: read a hook payload from stdin, record it, and
//! print the host's continue contract. It never blocks the host: past the
//! options, nothing it reads or cannot write changes the contract or the
//! exit code. It starts no tend: the nightly timer `daisugi install` sets
//! up is the one way to tend in the background.

use std::io::Read;

use super::{exit, parse_args, Env, Opt, Res};

const EVENTS: &[&str] = &[
    "pre_tool_use",
    "stop",
    "notification",
    "subagent_start",
    "subagent_stop",
];

impl Env {
    pub(super) fn hook_record(&mut self, args: &[String]) -> Res {
        const CMD: &str = "hook record";
        let opts = [
            Opt::val(&["--captures-root"], "PATH", ""),
            Opt::val(&["--format"], "TEXT", "Host runtime stdout contract: claude | codex | hermes | openclaw."),
            Opt::val(
                &["--event"],
                "TEXT",
                "Which host hook this is wired to: pre_tool_use (default, records the tool call) | stop (session \
                 went idle) | notification (a permission prompt or an idle-prompt notification) | subagent_start | \
                 subagent_stop, which report a subagent row under the pane in coppice.",
            ),
        ];
        let p = parse_args(args, &opts, 0).map_err(|m| self.usage_stop(CMD, m))?;
        if p.help {
            return self.cmd_help(
                CMD,
                "",
                "Read a hook payload from stdin, record it, return the host's continue contract.",
                &opts,
            );
        }
        let root = p.str(
            "--captures-root",
            &super::wardenroot::join(&self.data_home(), "captures"),
        );
        let fmt = p.str("--format", "claude");
        let event = p.str("--event", "pre_tool_use");
        if !EVENTS.contains(&event.as_str()) {
            self.errf(
                "Error: --event must be one of pre_tool_use, stop, notification, subagent_start, subagent_stop.\n",
            );
            return exit(1);
        }
        let mut raw = Vec::new();
        if std::io::stdin().lock().read_to_end(&mut raw).is_err() {
            raw.clear();
        }
        let contract = crate::warden::hookrecord::hook_record(&raw, &root, &fmt, &event, &self.env);
        self.out(&format!("{contract}\n"));
        Ok(())
    }
}
