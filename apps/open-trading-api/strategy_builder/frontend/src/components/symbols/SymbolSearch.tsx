"use client";

import { useState, useEffect, useRef, useCallback } from "react";
import { Search, X } from "@/generated/frontend-shared/ui/icons";
import { useOutsideClick } from "@/generated/frontend-shared/hooks/use-outside-click";
import { searchSymbols } from "@/lib/api/symbols";
import type { Symbol } from "@/types/symbols";

interface SymbolSearchProps {
  onSelect: (symbol: Symbol) => void;
  placeholder?: string;
  className?: string;
}

export function SymbolSearch({
  onSelect,
  placeholder = "종목 검색 (코드 또는 이름)",
  className = "",
}: SymbolSearchProps) {
  const [query, setQuery] = useState("");
  const [results, setResults] = useState<Symbol[]>([]);
  const [isOpen, setIsOpen] = useState(false);
  const [isLoading, setIsLoading] = useState(false);
  const [highlightIndex, setHighlightIndex] = useState(-1);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const debounceRef = useRef<NodeJS.Timeout | null>(null);
  const requestSeqRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);

  const cancelInFlight = useCallback(() => {
    requestSeqRef.current += 1;
    abortRef.current?.abort();
    abortRef.current = null;
  }, []);

  // Debounced search
  const doSearch = useCallback(async (searchQuery: string) => {
    cancelInFlight();
    if (!searchQuery.trim()) {
      setResults([]);
      setIsOpen(false);
      setIsLoading(false);
      return;
    }

    const seq = requestSeqRef.current;
    const controller = new AbortController();
    abortRef.current = controller;
    setIsLoading(true);
    try {
      const response = await searchSymbols(
        searchQuery,
        10,
        undefined,
        { isCancelled: () => seq !== requestSeqRef.current || controller.signal.aborted },
        { signal: controller.signal },
      );
      if (seq !== requestSeqRef.current || controller.signal.aborted) return;
      setResults(response.items);
      setIsOpen(response.items.length > 0);
      setHighlightIndex(-1);
    } catch (error) {
      if (seq !== requestSeqRef.current || controller.signal.aborted) return;
      console.error("Search failed:", error);
      setResults([]);
    } finally {
      if (seq === requestSeqRef.current) {
        setIsLoading(false);
        if (abortRef.current === controller) abortRef.current = null;
      }
    }
  }, [cancelInFlight]);

  useEffect(() => {
    if (debounceRef.current) {
      clearTimeout(debounceRef.current);
    }

    debounceRef.current = setTimeout(() => {
      void doSearch(query);
    }, 200);

    return () => {
      if (debounceRef.current) {
        clearTimeout(debounceRef.current);
      }
    };
  }, [query, doSearch]);

  useEffect(() => cancelInFlight, [cancelInFlight]);

  // Close on click outside
  useOutsideClick([listRef, inputRef], () => setIsOpen(false));

  const handleSelect = (symbol: Symbol) => {
    onSelect(symbol);
    setQuery("");
    setResults([]);
    setIsOpen(false);
  };

  const handleKeyDown = (e: React.KeyboardEvent) => {
    if (!isOpen || results.length === 0) return;

    switch (e.key) {
      case "ArrowDown":
        e.preventDefault();
        setHighlightIndex((prev) => Math.min(prev + 1, results.length - 1));
        break;
      case "ArrowUp":
        e.preventDefault();
        setHighlightIndex((prev) => Math.max(prev - 1, 0));
        break;
      case "Enter":
        e.preventDefault();
        if (highlightIndex >= 0 && highlightIndex < results.length) {
          handleSelect(results[highlightIndex]);
        }
        break;
      case "Escape":
        setIsOpen(false);
        break;
    }
  };

  return (
    <div className={`relative ${className}`}>
      <div className="relative">
        <Search className="absolute left-3 top-1/2 -translate-y-1/2 w-4 h-4 text-slate-400" />
        <input
          ref={inputRef}
          type="text"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={handleKeyDown}
          onFocus={() => query && results.length > 0 && setIsOpen(true)}
          placeholder={placeholder}
          className="w-full pl-10 pr-8 py-2 rounded-lg border border-slate-200 bg-[var(--ds-surface)] text-sm focus:outline-none focus:ring-2 focus:ring-blue-500"
        />
        {query && !isLoading && (
          <button
            type="button"
            aria-label="검색어 지우기"
            onClick={() => {
              cancelInFlight();
              setQuery("");
              setResults([]);
              setIsOpen(false);
              setIsLoading(false);
            }}
            className="absolute right-3 top-1/2 -translate-y-1/2 p-0.5 rounded hover:bg-slate-100"
          >
            <X className="w-3 h-3 text-slate-400" />
          </button>
        )}
        {isLoading && (
          <div className="absolute right-3 top-1/2 -translate-y-1/2">
            <div className="w-4 h-4 border-2 border-blue-500 border-t-transparent rounded-full animate-spin" />
          </div>
        )}
      </div>

      {/* Results dropdown */}
      {isOpen && results.length > 0 && (
        <div
          ref={listRef}
          className="absolute top-full left-0 right-0 mt-1 bg-[var(--ds-surface)] border border-slate-200 rounded-lg shadow-lg z-50 max-h-64 overflow-y-auto"
        >
          {results.map((symbol, index) => (
            <button
              key={symbol.code}
              type="button"
              onClick={() => handleSelect(symbol)}
              className={`w-full flex items-center justify-between px-3 py-2 text-left hover:bg-slate-50 ${
                index === highlightIndex ? "bg-slate-100" : ""
              }`}
            >
              <div>
                <span className="font-mono text-sm font-medium text-slate-700">
                  {symbol.code}
                </span>
                <span className="ml-2 text-sm text-slate-600">
                  {symbol.name}
                </span>
              </div>
              <span className={`text-xs px-1.5 py-0.5 rounded ${
                symbol.exchange === "kospi"
                  ? "bg-[color-mix(in_srgb,var(--ds-primary)_14%,var(--ds-surface))] text-[var(--ds-ink-secondary)]"
                  : symbol.exchange === "kosdaq"
                    ? "bg-[color-mix(in_srgb,var(--ds-sticker-purple)_20%,var(--ds-surface))] text-[var(--ds-ink-secondary)]"
                    : "bg-slate-200 text-slate-600"
              }`}>
                {symbol.exchange_name || "—"}
              </span>
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

export default SymbolSearch;
