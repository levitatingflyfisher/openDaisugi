"""Tests for the bwrap --unshare-net backstop on pure offline envelopes."""

from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "clients"))

from fence_cases import base  # noqa: E402

from opendaisugi.fence import plan, sandbox  # noqa: E402
from opendaisugi.models import Envelope, Permission  # noqa: E402


def _offline_envelope() -> Envelope:
    return Envelope(
        generated_by="test",
        task="offline build",
        permissions=Permission(
            file_read=["./**"],
            file_write=["./build/**"],
            network=False,
            network_hosts=[],
        ),
    )


def test_offline_envelope_model_injects_unshare_net_via_inp():
    inp = base(envelope=_offline_envelope())
    args = sandbox(plan(inp), inp)
    assert "--unshare-net" in args


def test_offline_envelope_model_injects_unshare_net_via_kwarg():
    inp = base()
    args = sandbox(plan(inp), inp, envelope=_offline_envelope())
    assert "--unshare-net" in args


def test_offline_envelope_dict_injects_unshare_net():
    inp = base(
        envelope={
            "file_read": [],
            "file_write": [],
            "network": False,
            "network_hosts": [],
        }
    )
    args = sandbox(plan(inp), inp)
    assert "--unshare-net" in args


def test_offline_envelope_model_dump_injects_unshare_net():
    inp = base(envelope=_offline_envelope().model_dump())
    args = sandbox(plan(inp), inp)
    assert "--unshare-net" in args


def test_network_true_does_not_inject_unshare_net():
    env = Envelope(
        generated_by="test",
        task="networked task",
        permissions=Permission(network=True, network_hosts=[]),
    )
    inp = base(envelope=env)
    args = sandbox(plan(inp), inp)
    assert "--unshare-net" not in args


def test_network_hosts_present_does_not_inject_unshare_net():
    # Even when network=False or network=True, non-empty network_hosts must NOT
    # trigger --unshare-net (zero false denials on allowlisted/loopback setups).
    for net_flag in (True, False):
        env = Envelope(
            generated_by="test",
            task="allowlisted host task",
            permissions=Permission(network=net_flag, network_hosts=["api.example.com"]),
        )
        inp = base(envelope=env)
        args = sandbox(plan(inp), inp)
        assert "--unshare-net" not in args, f"unexpected --unshare-net for network={net_flag}"

        dict_inp = base(
            envelope={
                "file_read": [],
                "file_write": [],
                "network": net_flag,
                "network_hosts": ["api.example.com"],
            }
        )
        assert "--unshare-net" not in sandbox(plan(dict_inp), dict_inp)


def test_unspecified_network_in_legacy_envelope_dict_does_not_inject_unshare_net():
    # Existing fence callers pass {"file_read": [...], "file_write": [...]} with
    # no network key. Keep them untouched so zero harnesses suffer false denials.
    inp = base(envelope={"file_read": ["./**"], "file_write": []})
    args = sandbox(plan(inp), inp)
    assert "--unshare-net" not in args
