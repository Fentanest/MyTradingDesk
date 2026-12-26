"""Core image build inputs contract.

`validate-all --full` compiles core-engine on the host, where every repository
file is visible. The Docker builder only sees what its Dockerfile copies. On
2026-09-23 a production `include_str!` of `contracts/domestic-session-contract.json`
(32864e35) passed the full gate and then broke the image build. This contract
closes that gap statically instead of adding a slow image build to the gate.
"""

from __future__ import annotations

import re
from pathlib import Path

from ._helpers import (
    dockerfile_stage_copies,
    production_rust_includes,
    rust_test_region_start,
)


ROOT = Path(__file__).resolve().parents[2]
CONTEXT = ROOT / "apps/open-trading-api"
CRATE = CONTEXT / "core-engine-rust"
DOCKERFILE = CRATE / "Dockerfile"
# Builder stage: WORKDIR /usr/src/app, crate sources under /usr/src/app/src.
BUILDER_CRATE = Path("/usr/src/app")


def _test_region_start(text: str) -> int:
    return rust_test_region_start(text)


def _production_includes() -> list[tuple[Path, str, Path]]:
    return production_rust_includes(CRATE)


def _builder_copies() -> set[tuple[str, str]]:
    return dockerfile_stage_copies(DOCKERFILE)


def test_production_includes_outside_src_are_copied_into_builder() -> None:
    includes = _production_includes()
    # Zero-selection guard: the session contract include is known production code.
    assert any(t.name == "domestic-session-contract.json" for _, _, t in includes), includes
    copies = _builder_copies()
    missing = []
    for source, literal, target in includes:
        context_rel = target.relative_to(CONTEXT).as_posix()
        container = (BUILDER_CRATE / source.parent.relative_to(CRATE) / literal)
        container = Path("/" + "/".join(p for p in container.as_posix().split("/") if p)).resolve()
        if (context_rel, container.as_posix()) not in copies:
            missing.append(f"{source.relative_to(ROOT)}: {literal} -> COPY {context_rel} {container}")
    assert not missing, "core Dockerfile builder stage lacks:\n" + "\n".join(missing)
