"""Exit and fork hooks, shared by the metrics client and the tracer."""

from __future__ import annotations

import atexit
import os
import weakref
from typing import Protocol


class _Closes(Protocol):
    def close(self) -> None: ...

    def _after_fork_in_child(self) -> None: ...


def register_process_hooks(owner: _Closes) -> None:
    """Close ``owner`` at interpreter exit, and tell it about a fork, while it is still in use.

    Call once per owner. The hooks hold it weakly, so a discarded one can be collected.
    """
    ref = weakref.ref(owner)

    def at_exit() -> None:
        found = ref()
        if found is not None:
            found.close()

    def after_fork_in_child() -> None:
        found = ref()
        if found is not None:
            found._after_fork_in_child()

    atexit.register(at_exit)
    os.register_at_fork(after_in_child=after_fork_in_child)
