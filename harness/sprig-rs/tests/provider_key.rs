//! A server that is not the provider's own gets no key from the environment,
//! on either wire. A key handed over with --key-fd still goes.

use std::io::{Read, Write};
use std::net::TcpListener;
use std::process::{Command, Stdio};
use std::time::Duration;

const ENV: [&str; 4] = ["OPENAI_API_KEY", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "SPRIG_API_KEY"];

/// Runs sprig against a server that answers 401, and returns all that the
/// server read. {} in an argument is the server's address.
fn sent(args: &[&str], base_env: Option<&str>, given: Option<&str>) -> String {
    let l = TcpListener::bind("127.0.0.1:0").unwrap();
    let addr = format!("http://{}", l.local_addr().unwrap());
    let server = std::thread::spawn(move || {
        let (mut s, _) = l.accept().unwrap();
        s.set_read_timeout(Some(Duration::from_secs(10))).unwrap();
        let (mut got, mut buf) = (Vec::new(), [0u8; 65536]);
        loop {
            let n = s.read(&mut buf).unwrap();
            got.extend_from_slice(&buf[..n]);
            let text = String::from_utf8_lossy(&got).to_lowercase();
            let Some((head, _)) = text.split_once("\r\n\r\n") else {
                assert!(n > 0, "the request ended early");
                continue;
            };
            let want: usize = head
                .lines()
                .find_map(|h| h.strip_prefix("content-length:"))
                .map_or(0, |v| v.trim().parse().unwrap());
            if n == 0 || got.len() >= head.len() + 4 + want {
                break;
            }
        }
        s.write_all(b"HTTP/1.1 401 Unauthorized\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}").unwrap();
        String::from_utf8_lossy(&got).into_owned()
    });
    let home = std::env::temp_dir().join(format!("sprig-key-{}", std::process::id()));
    std::fs::create_dir_all(&home).unwrap();
    // The shell puts the given key on descriptor 3, as a caller does.
    let mut c = Command::new("/bin/sh");
    c.arg("-c");
    match given {
        Some(key) => {
            let f = home.join("key");
            std::fs::write(&f, key).unwrap();
            c.arg(format!("exec \"$@\" 3<'{}'", f.display()));
        }
        None => {
            c.arg("exec \"$@\"");
        }
    }
    c.arg("sh").arg(env!("CARGO_BIN_EXE_sprig"));
    if given.is_some() {
        c.args(["--key-fd", "3"]);
    }
    c.args(args.iter().map(|a| a.replace("{}", &addr)));
    c.args(["--model", "m", "--warden=false", "hi"]);
    c.env_clear().env("PATH", "/usr/bin:/bin").env("HOME", &home).env("XDG_STATE_HOME", &home);
    for n in ENV {
        c.env(n, format!("test-env-key-{n}"));
    }
    if let Some(n) = base_env {
        c.env(n, &addr);
    }
    let out = c.current_dir(&home).stdin(Stdio::null()).output().unwrap();
    let err = String::from_utf8_lossy(&out.stderr).into_owned();
    assert!(!out.status.success(), "{args:?}: the server's 401 was lost");
    assert!(err.contains("401"), "{args:?}: {err}");
    let got = server.join().unwrap();
    let _ = std::fs::remove_dir_all(&home);
    got
}

#[test]
fn environment_keys_go_to_their_provider_only() {
    let wires: [(&[&str], Option<&str>); 3] = [
        (&["--wire", "openai", "--base-url", "{}/v1"], None),
        (&["--wire", "anthropic", "--base-url", "{}"], None),
        (&["--wire", "anthropic"], Some("ANTHROPIC_BASE_URL")),
    ];
    for (args, base_env) in wires {
        let got = sent(args, base_env, None);
        assert!(!got.contains("test-env-key"), "{args:?}: the server got {got}");
        let got = sent(args, base_env, Some("test-given-key"));
        assert!(got.contains("test-given-key") && !got.contains("test-env-key"), "{args:?}: the server got {got}");
    }

    // The provider's own address still gets its key.
    for n in ENV {
        std::env::set_var(n, format!("test-env-key-{n}"));
    }
    std::env::remove_var("ANTHROPIC_BASE_URL");
    for base in ["", "https://api.openai.com/v1"] {
        let m = sprig::model_openai::new_openai_model(b"", false, base, "m").unwrap();
        assert_eq!(m.key, b"test-env-key-OPENAI_API_KEY");
    }
    for base in ["", "https://api.anthropic.com/"] {
        let m = sprig::model_api::new_api_model_for(b"", false, base).unwrap();
        assert_eq!(m.key, b"test-env-key-ANTHROPIC_API_KEY");
    }
}
