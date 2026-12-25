"use client";

import { groupThousands } from "@/lib/number-parse";

/** Order-only editing: keep decimal text (including a trailing dot) losslessly. */
export function normalizeOrderInput(value: string, decimals: boolean): string | null {
  const raw = value.replaceAll(",", "").trim();
  return (decimals ? /^\d*(?:\.\d*)?$/ : /^\d*$/).test(raw) ? raw : null;
}

export function formatOrderInput(raw: string): string {
  const [integer, fraction] = raw.split(".");
  return groupThousands(integer) + (fraction === undefined ? "" : `.${fraction}`);
}

/** Invalid/empty limit prices remain non-orderable; never strip a decimal point. */
export function parseOrderPrice(value: string, market: "kr" | "us"): number {
  const raw = normalizeOrderInput(value, market === "us");
  const price = raw ? Number(raw) : 0;
  return Number.isFinite(price) ? price : 0;
}

export function DeskOrderNumberInput({
  value,
  decimals = false,
  disabled = false,
  placeholder,
  onValueChange,
}: {
  value: string;
  decimals?: boolean;
  disabled?: boolean;
  placeholder: string;
  onValueChange: (raw: string) => void;
}) {
  const display = disabled ? "" : formatOrderInput(value);
  const update = (input: HTMLInputElement, edited: string, caret: number) => {
    const raw = normalizeOrderInput(edited, decimals);
    if (raw === null) {
      input.value = display;
      input.setSelectionRange(Math.min(caret, display.length), Math.min(caret, display.length));
      return;
    }
    const prefixLength = edited.slice(0, caret).replaceAll(",", "").trimStart().length;
    const formatted = formatOrderInput(raw);
    let nextCaret = 0;
    let digits = 0;
    while (nextCaret < formatted.length && digits < prefixLength) {
      if (formatted[nextCaret] !== ",") digits++;
      nextCaret++;
    }
    // Restore selection immediately, including edits that leave the raw value unchanged.
    input.value = formatted;
    input.setSelectionRange(nextCaret, nextCaret);
    onValueChange(raw);
  };
  return <input
    className="ds-input"
    type="text"
    inputMode={decimals ? "decimal" : "numeric"}
    value={display}
    disabled={disabled}
    placeholder={placeholder}
    onChange={(event) => update(event.currentTarget, event.currentTarget.value, event.currentTarget.selectionStart ?? event.currentTarget.value.length)}
    onKeyDown={(event) => {
      const input = event.currentTarget;
      const start = input.selectionStart;
      if (event.ctrlKey || event.metaKey || event.altKey || event.shiftKey || start === null || start !== input.selectionEnd) return;
      // A separator is display-only: deleting beside it must remove the adjacent digit.
      if (event.key === "Backspace" && input.value[start - 1] === ",") {
        event.preventDefault();
        update(input, input.value.slice(0, start - 2) + input.value.slice(start), start - 2);
      } else if (event.key === "Delete" && input.value[start] === ",") {
        event.preventDefault();
        update(input, input.value.slice(0, start) + input.value.slice(start + 2), start);
      }
    }}
  />;
}
