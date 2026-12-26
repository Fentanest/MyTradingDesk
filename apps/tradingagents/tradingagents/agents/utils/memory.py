"""Append-only markdown decision log for TradingAgents."""

import contextlib
import re
from pathlib import Path

from tradingagents.agents.utils.rating import parse_rating
from tradingagents.dataflows.utils import locked, replace_file


class TradingMemoryLog:
    """Append-only markdown log of trading decisions and reflections."""

    # HTML comment: cannot appear in LLM prose output, safe as a hard delimiter
    _SEPARATOR = "\n\n<!-- ENTRY_END -->\n\n"
    # Precompiled patterns — avoids re-compilation on every load_entries() call
    _DECISION_RE = re.compile(r"DECISION:\n(.*?)(?=\nREFLECTION:|\Z)", re.DOTALL)
    _REFLECTION_RE = re.compile(r"REFLECTION:\n(.*?)$", re.DOTALL)

    def __init__(self, config: dict = None):
        cfg = config or {}
        self._log_path = None
        path = cfg.get("memory_log_path")
        if path:
            self._log_path = Path(path).expanduser()
            self._log_path.parent.mkdir(parents=True, exist_ok=True)
        # Optional cap on resolved entries. None disables rotation.
        self._max_entries = cfg.get("memory_log_max_entries")

    # --- Write path (Phase A) ---

    def store_decision(
        self,
        ticker: str,
        trade_date: str,
        final_trade_decision: str,
        research_run_id: str | None = None,
    ) -> None:
        """Append pending entry at end of propagate(). No LLM call."""
        if not self._log_path:
            return
        with locked(self._log_path):
            # Idempotency guard: fast raw-text scan instead of full parse. Any entry
            # for this ticker and date blocks another, pending or settled: a re-run
            # after the outcome landed would otherwise count the same decision twice
            # in past context and in every aggregate over the log.
            if self._log_path.exists():
                raw = self._log_path.read_text(encoding="utf-8")
                for line in raw.splitlines():
                    if line.startswith(f"[{trade_date} | {ticker} |") and line.endswith("]"):
                        return
            rating = parse_rating(final_trade_decision)
            run_field = f" | run={research_run_id.strip()}" if research_run_id and research_run_id.strip() else ""
            tag = f"[{trade_date} | {ticker} | {rating}{run_field} | pending]"
            entry = f"{tag}\n\nDECISION:\n{final_trade_decision}{self._SEPARATOR}"
            with open(self._log_path, "a", encoding="utf-8") as f:
                f.write(entry)

    def settling(self, wait: bool = True):
        """Hold the log for one settlement pass at a time, across threads and processes.

        A pass reads the pending entries, asks the model for a reflection on
        each and writes it; two passes at once would pay for the same
        reflections. A separate lock from the one each write takes. Yields
        whether it is held; with ``wait=False`` another pass is not waited for.
        """
        if not self._log_path:
            return contextlib.nullcontext(True)
        return locked(f"{self._log_path}.settle", wait=wait)

    # --- Read path (Phase A) ---

    def load_entries(self) -> list[dict]:
        """Parse all entries from log. Returns list of dicts."""
        if not self._log_path or not self._log_path.exists():
            return []
        text = self._log_path.read_text(encoding="utf-8")
        raw_entries = [e.strip() for e in text.split(self._SEPARATOR) if e.strip()]
        entries = []
        for raw in raw_entries:
            parsed = self._parse_entry(raw)
            if parsed:
                entries.append(parsed)
        return entries

    def get_pending_entries(self) -> list[dict]:
        """Return entries with outcome:pending (for Phase B)."""
        return [e for e in self.load_entries() if e.get("pending")]

    def get_past_context(
        self,
        ticker: str,
        n_same: int = 5,
        n_cross: int = 3,
        as_of: str | None = None,
    ) -> str:
        """Return lessons known by ``as_of``; live callers remain unfiltered."""
        entries = [e for e in self.load_entries() if not e.get("pending")]
        if as_of is not None:
            entries = [
                e for e in entries
                if e.get("resolved") and e["resolved"] <= as_of
            ]
        if not entries:
            return ""

        same, cross = [], []
        # Most recent by decision date, then by the later write: a backfill writes
        # older decisions last.
        newest = sorted(range(len(entries)), key=lambda i: (entries[i]["date"], i), reverse=True)
        for e in (entries[i] for i in newest):
            if len(same) >= n_same and len(cross) >= n_cross:
                break
            if e["ticker"] == ticker and len(same) < n_same:
                same.append(e)
            elif e["ticker"] != ticker and len(cross) < n_cross:
                cross.append(e)

        if not same and not cross:
            return ""

        parts = []
        if same:
            parts.append(f"Past analyses of {ticker} (most recent first):")
            parts.extend(self._format_full(e) for e in same)
        if cross:
            parts.append("Recent cross-ticker lessons:")
            parts.extend(self._format_reflection_only(e) for e in cross)
        return "\n\n".join(parts)

    # --- Update path (Phase B) ---

    def _replace_log(self, text: str) -> None:
        replace_file(
            self._log_path,
            lambda temp: Path(temp).write_text(text, encoding="utf-8"),
            ignore_permission_error=False,
        )
        # The old writer used a single shared ``<name>.tmp`` path; clean up a
        # stale copy left behind by an older process.
        self._log_path.with_suffix(".tmp").unlink(missing_ok=True)

    def update_with_outcome(
        self,
        ticker: str,
        trade_date: str,
        raw_return: float,
        alpha_return: float,
        holding_days: int,
        reflection: str,
        resolution_date: str | None = None,
    ) -> bool:
        """Replace pending tag and append REFLECTION section using atomic write.

        Returns whether an entry was updated: False when the decision was no
        longer pending (another pass settled it first).

        Finds the first pending entry matching (trade_date, ticker), updates
        its tag with return figures, and appends a REFLECTION section.  Uses
        a temp-file + os.replace() so a crash mid-write never corrupts the log.
        """
        if not self._log_path or not self._log_path.exists():
            return False
        with locked(self._log_path):
            text = self._log_path.read_text(encoding="utf-8")
            blocks = text.split(self._SEPARATOR)

            pending_prefix = f"[{trade_date} | {ticker} |"
            raw_pct = f"{raw_return:+.1%}"
            alpha_pct = f"{alpha_return:+.1%}"

            updated = False
            new_blocks = []
            for block in blocks:
                stripped = block.strip()
                if not stripped:
                    new_blocks.append(block)
                    continue

                lines = stripped.splitlines()
                tag_line = lines[0].strip()

                if (
                    not updated
                    and tag_line.startswith(pending_prefix)
                    and tag_line.endswith("| pending]")
                ):
                    # Parse rating from the existing pending tag
                    fields = [f.strip() for f in tag_line[1:-1].split("|")]
                    rating = fields[2]
                    run_field = fields[3] if len(fields) > 3 and fields[3].startswith("run=") else None
                    new_tag = self._resolved_tag(
                        trade_date,
                        ticker,
                        rating,
                        raw_pct,
                        alpha_pct,
                        holding_days,
                        resolution_date,
                        run_field=run_field,
                    )
                    rest = "\n".join(lines[1:])
                    new_blocks.append(
                        f"{new_tag}\n\n{rest.lstrip()}\n\nREFLECTION:\n{reflection}"
                    )
                    updated = True
                else:
                    new_blocks.append(block)

            if not updated:
                return False

            new_blocks = self._apply_rotation(new_blocks)
            new_text = self._SEPARATOR.join(new_blocks)
            self._replace_log(new_text)
            return True

    def batch_update_with_outcomes(self, updates: list[dict]) -> None:
        """Apply multiple outcome updates in a single read + atomic write.

        Each element of updates must have keys: ticker, trade_date,
        raw_return, alpha_return, holding_days, reflection.
        """
        if not self._log_path or not self._log_path.exists() or not updates:
            return
        with locked(self._log_path):
            text = self._log_path.read_text(encoding="utf-8")
            blocks = text.split(self._SEPARATOR)

            # Build lookup keyed by (trade_date, ticker) for O(1) dispatch
            update_map = {(u["trade_date"], u["ticker"]): u for u in updates}

            new_blocks = []
            for block in blocks:
                stripped = block.strip()
                if not stripped:
                    new_blocks.append(block)
                    continue

                lines = stripped.splitlines()
                tag_line = lines[0].strip()

                matched = False
                for (trade_date, ticker), upd in list(update_map.items()):
                    pending_prefix = f"[{trade_date} | {ticker} |"
                    if tag_line.startswith(pending_prefix) and tag_line.endswith("| pending]"):
                        fields = [f.strip() for f in tag_line[1:-1].split("|")]
                        rating = fields[2]
                        raw_pct = f"{upd['raw_return']:+.1%}"
                        alpha_pct = f"{upd['alpha_return']:+.1%}"
                        run_field = (
                            fields[3]
                            if len(fields) > 3 and fields[3].startswith("run=")
                            else None
                        )
                        new_tag = self._resolved_tag(
                            trade_date,
                            ticker,
                            rating,
                            raw_pct,
                            alpha_pct,
                            upd["holding_days"],
                            upd.get("resolution_date"),
                            run_field=run_field,
                        )
                        rest = "\n".join(lines[1:])
                        new_blocks.append(
                            f"{new_tag}\n\n{rest.lstrip()}\n\nREFLECTION:\n{upd['reflection']}"
                        )
                        del update_map[(trade_date, ticker)]
                        matched = True
                        break

                if not matched:
                    new_blocks.append(block)

            new_blocks = self._apply_rotation(new_blocks)
            new_text = self._SEPARATOR.join(new_blocks)
            self._replace_log(new_text)

    def update_with_realized_execution(
        self,
        research_run_id: str,
        ticker: str,
        raw_return: float,
        holding_days: int,
        evidence: str,
    ) -> bool:
        """Resolve one pending entry from an owned watch-bot closing fill.

        Benchmark alpha is deliberately recorded as ``n/a``: an execution fill
        proves realised P&L but does not prove a benchmark counterfactual.
        """
        if not self._log_path or not self._log_path.exists():
            return False
        with locked(self._log_path):
            text = self._log_path.read_text(encoding="utf-8")
            blocks = text.split(self._SEPARATOR)
            run_marker = f"run={research_run_id}"
            updated = False
            next_blocks = []
            for block in blocks:
                stripped = block.strip()
                lines = stripped.splitlines() if stripped else []
                if not updated and lines and run_marker in lines[0] and lines[0].endswith("| pending]"):
                    fields = [f.strip() for f in lines[0][1:-1].split("|")]
                    if len(fields) >= 5 and fields[1] == ticker:
                        tag = (
                            f"[{fields[0]} | {fields[1]} | {fields[2]} | {run_marker}"
                            f" | {raw_return:+.1%} | n/a | {holding_days}d]"
                        )
                        rest = "\n".join(lines[1:])
                        next_blocks.append(
                            f"{tag}\n\n{rest.lstrip()}\n\nREFLECTION:\n{evidence}"
                        )
                        updated = True
                        continue
                next_blocks.append(block)
            if not updated:
                return False
            next_blocks = self._apply_rotation(next_blocks)
            self._replace_log(self._SEPARATOR.join(next_blocks))
            return True

    # --- Helpers ---

    @staticmethod
    def _resolved_tag(
        trade_date,
        ticker,
        rating,
        raw_pct,
        alpha_pct,
        holding_days,
        resolution_date,
        *,
        run_field=None,
    ) -> str:
        """Build a resolved tag while retaining the fork's run ownership."""
        fields = [trade_date, ticker, rating]
        if run_field:
            fields.append(run_field)
        fields.extend([raw_pct, alpha_pct, f"{holding_days}d"])
        if resolution_date:
            fields.append(f"resolved:{resolution_date}")
        return "[" + " | ".join(fields) + "]"

    def _apply_rotation(self, blocks: list[str]) -> list[str]:
        """Drop the oldest-dated resolved blocks when their count exceeds max_entries.

        Pending blocks are always kept (they represent unprocessed work).
        Returns ``blocks`` unchanged when rotation is disabled or under cap.
        """
        if not self._max_entries or self._max_entries <= 0:
            return blocks

        # Tag each block with (block, is_resolved, decision date) from its tag line.
        decisions = []
        for block in blocks:
            stripped = block.strip()
            if not stripped:
                decisions.append((block, False, ""))
                continue
            tag_line = stripped.splitlines()[0].strip()
            is_resolved = (
                tag_line.startswith("[")
                and tag_line.endswith("]")
                and not tag_line.endswith("| pending]")
            )
            decisions.append((block, is_resolved, tag_line[1:].split("|")[0].strip()))

        resolved_count = sum(1 for _, r, _ in decisions if r)
        if resolved_count <= self._max_entries:
            return blocks

        # The oldest by decision date, then by position: a backfill writes older
        # decisions last.
        resolved = [i for i, (_, is_resolved, _) in enumerate(decisions) if is_resolved]
        dated = sorted(resolved, key=lambda i: (decisions[i][2], i))
        dropped = set(dated[:resolved_count - self._max_entries])
        return [block for i, (block, _, _) in enumerate(decisions) if i not in dropped]

    def _parse_entry(self, raw: str) -> dict | None:
        lines = raw.strip().splitlines()
        if not lines:
            return None
        tag_line = lines[0].strip()
        if not (tag_line.startswith("[") and tag_line.endswith("]")):
            return None
        fields = [f.strip() for f in tag_line[1:-1].split("|")]
        if len(fields) < 4:
            return None
        run_field = fields[3] if fields[3].startswith("run=") else None
        value_offset = 4 if run_field else 3
        resolved = None
        for field in fields[value_offset + 3:]:
            if field.startswith("resolved:"):
                resolved = field[len("resolved:"):].strip()
        entry = {
            "date": fields[0],
            "ticker": fields[1],
            "rating": fields[2],
            "run_id": run_field[4:] if run_field else None,
            "pending": fields[value_offset] == "pending",
            "raw": fields[value_offset] if fields[value_offset] != "pending" else None,
            "alpha": fields[value_offset + 1] if len(fields) > value_offset + 1 else None,
            "holding": fields[value_offset + 2] if len(fields) > value_offset + 2 else None,
            "resolved": resolved,
        }
        body = "\n".join(lines[1:]).strip()
        decision_match = self._DECISION_RE.search(body)
        reflection_match = self._REFLECTION_RE.search(body)
        entry["decision"] = decision_match.group(1).strip() if decision_match else ""
        entry["reflection"] = reflection_match.group(1).strip() if reflection_match else ""
        return entry

    def _format_full(self, e: dict) -> str:
        raw = e["raw"] or "n/a"
        alpha = e["alpha"] or "n/a"
        holding = e["holding"] or "n/a"
        tag = f"[{e['date']} | {e['ticker']} | {e['rating']} | {raw} | {alpha} | {holding}]"
        parts = [tag, f"DECISION:\n{e['decision']}"]
        if e["reflection"]:
            parts.append(f"REFLECTION:\n{e['reflection']}")
        return "\n\n".join(parts)

    def _format_reflection_only(self, e: dict) -> str:
        tag = f"[{e['date']} | {e['ticker']} | {e['rating']} | {e['raw'] or 'n/a'}]"
        if e["reflection"]:
            return f"{tag}\n{e['reflection']}"
        text = e["decision"][:300]
        suffix = "..." if len(e["decision"]) > 300 else ""
        return f"{tag}\n{text}{suffix}"
