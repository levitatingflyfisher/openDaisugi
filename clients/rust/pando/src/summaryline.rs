//! The owner's way: the model that is talking writes the bottom
//! line for its own reply, at the end of the reply, so no model loads during
//! the day to summarize it. The line becomes the reply's node; the merges
//! above run in the nightly batch. The twin of Go's pando summaryline.go.

use super::chat::DEFAULT_NODE_BYTES;

const LINE_OPEN: &str = "<pando-line>";
const LINE_CLOSE: &str = "</pando-line>";

/// What every view context asks of the agent that reads it.
pub fn line_ask() -> String {
    format!(
        "End each reply with one line for this memory: {LINE_OPEN}what you did or found, in at most {DEFAULT_NODE_BYTES} bytes{LINE_CLOSE}."
    )
}

/// The last <pando-line>...</pando-line> in a reply, trimmed, or "" when
/// there is none.
pub fn reply_line(text: &str) -> String {
    let Some(end) = text.rfind(LINE_CLOSE) else {
        return String::new();
    };
    let Some(start) = text[..end].rfind(LINE_OPEN) else {
        return String::new();
    };
    text[start + LINE_OPEN.len()..end].trim().to_string()
}
