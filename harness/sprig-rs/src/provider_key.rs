//! Which server may have a provider's key from the environment.

use std::os::unix::ffi::OsStrExt;

/// Reads a provider's key from the environment for a call to base. The key
/// goes to its provider's own host over https and nowhere else: any other
/// server (a local model, a router, a mistyped address) gets a key only
/// when the operator hands one over with --key-fd. provider is the wire's
/// default base.
pub fn provider_key(base: &str, provider: &str, name: &str) -> Vec<u8> {
    if !same_provider(base, provider) {
        return Vec::new();
    }
    std::env::var_os(name)
        .map(|v| v.as_bytes().trim_ascii().to_vec())
        .unwrap_or_default()
}

/// Whether base is the provider's own host over https. It reads the address
/// with the parser that the request uses, so both mean the same host.
fn same_provider(base: &str, provider: &str) -> bool {
    let (Ok(b), Ok(p)) = (crate::http::split_url(base), crate::http::split_url(provider)) else {
        return false;
    };
    let authority = base.split("//").nth(1).unwrap_or("").split(['/', '?', '#']).next();
    b.tls && b.port == 443 && b.host.eq_ignore_ascii_case(&p.host) && !authority.unwrap_or("").contains('@')
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn same_provider_is_the_host_over_https() {
        for (base, want) in [
            ("https://api.openai.com/v1", true),
            ("https://api.openai.com/v1/", true),
            ("https://API.OpenAI.com", true),
            ("https://api.openai.com:443/v1", true),
            ("http://api.openai.com/v1", false),
            ("http://api.openai.com:443/v1", false),
            ("https://api.openai.com:8443/v1", false),
            ("https://api.openai.com.evil.example", false),
            ("https://evil.example/api.openai.com", false),
            ("https://evil.example//api.openai.com", false),
            ("https://api.openai.com@evil.example/", false),
            ("https://x@api.openai.com/v1", false),
            ("https://evil.example\\@api.openai.com/v1", false),
            ("http://127.0.0.1:11434/v1", false),
            ("api.openai.com/v1", false),
            ("", false),
        ] {
            assert_eq!(same_provider(base, crate::model_openai::DEFAULT_OPENAI_BASE), want, "{base:?}");
        }
    }
}
