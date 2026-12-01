"""The user's home from the password database, never ``$HOME``.

Any process can set ``HOME``; the password database is the account's own
record (security O42 review, and the distill-pointers Medium). The transcript
check (``hook.transcript_ok``, ``hook.resolve_pointer``) and the public
view's ``~`` rewrite take their home from here. Go has the same rule in
``pando.WardenHome``.
"""

from __future__ import annotations

import os
import posixpath
import pwd


def _lookup() -> str:
    """The password database's home for this uid. A test swaps this
    function; nothing else does, and no environment variable can."""
    return pwd.getpwuid(os.getuid()).pw_dir


def user_home() -> str | None:
    """The home of the user this process runs as, normalized, or None when
    the uid has no entry or its home is not an absolute path (fail closed)."""
    try:
        home = _lookup()
    except (KeyError, OSError):
        return None
    if not isinstance(home, str) or not home.startswith("/"):
        return None
    return posixpath.normpath(home)
