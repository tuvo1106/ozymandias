"""Shared plumbing for integrations that wrap a library's methods."""

from __future__ import annotations

import logging
from collections.abc import Callable
from typing import Any

_log = logging.getLogger("ozy")

_MISSING = object()


def active_span() -> Any:
    """The tracer's active span, or ``None``."""
    from .. import tracer

    return tracer.current_span()


class PatchSet:
    """Wrap attributes on classes and undo every wrap later.

    A method *inherited* from a base class is removed again on undo, not copied onto the subclass: a
    copy would hide a later patch of the base.
    """

    def __init__(self) -> None:
        """Create an empty set (nothing patched)."""
        self._saved: list[tuple[Any, str, Any]] = []

    @property
    def active(self) -> bool:
        """Whether anything is currently patched."""
        return bool(self._saved)

    def wrap(self, owner: Any, attr: str, factory: Callable[[Any], Any]) -> None:
        """Replace ``owner.attr`` with ``factory(original)``; remember how to undo it."""
        original = getattr(owner, attr)
        own = vars(owner).get(attr, _MISSING)
        replacement = factory(original)
        replacement.__ozy_wrapped__ = True
        self._saved.append((owner, attr, own))
        setattr(owner, attr, replacement)

    def undo(self) -> None:
        """Restore every attribute, newest first. Never raises."""
        while self._saved:
            owner, attr, own = self._saved.pop()
            try:
                if own is _MISSING:
                    delattr(owner, attr)
                else:
                    setattr(owner, attr, own)
            except Exception:
                _log.warning("ozy: could not restore %s.%s", owner, attr, exc_info=True)
