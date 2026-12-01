//! The Calm TUI: one active conversation viewport, an optional responsive
//! 24-column conversation list sidebar, an inline approval card, a centered
//! ctrl-k command/switcher palette, and opt-in raw terminal mode.

pub mod act;
pub mod chat;
pub mod facts;
pub mod firstrun;
pub mod journal;
pub mod keys;
pub mod model;
pub mod palette;
pub mod prompt;
pub mod rail;
pub mod railtree;
pub mod recent;
pub mod render;
pub mod run;
pub mod speak;
pub mod stackline;
pub mod tree;
pub mod voice;
pub mod voicekey;

#[cfg(test)]
mod tests;
#[cfg(test)]
mod tests_run;

pub use firstrun::first_run;
pub use run::{run, FloorErr, Options};
