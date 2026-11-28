const domesticShortCode = /^[0-9][0-9A-Z]{5}$/;

export function normalizeDomesticStockCode(code: string | null | undefined) {
  if (typeof code !== "string") return "";
  const trimmed = code.trim();
  if (!/^[0-9A-Za-z]+$/.test(trimmed)) return "";

  let symbol = trimmed.toUpperCase();
  // Domestic catalog and watchlist rows wrap a six-character short code in A.
  // Also accept the existing A-prefixed short numeric input.
  if (symbol.startsWith("A") && (domesticShortCode.test(symbol.slice(1)) || /^A[0-9]{1,6}$/.test(symbol))) {
    symbol = symbol.slice(1);
  }
  if (/^[0-9]{1,6}$/.test(symbol)) return symbol.padStart(6, "0");
  return domesticShortCode.test(symbol) ? symbol : "";
}

// Some KIS/LS order rows carry the broker's Q-prefixed ETN identifier.
export function normalizeDomesticOrderCode(code: string | null | undefined) {
  const value = typeof code === "string" ? code.trim() : "";
  return /^[Qq][0-9]{6}$/.test(value) ? value.toUpperCase() : normalizeDomesticStockCode(code);
}

export function normalizeDomesticStockCodeWithPrefix(
  code: string | null | undefined,
) {
  const normalized = normalizeDomesticStockCode(code);
  return normalized ? `A${normalized}` : "";
}

export function displayDomesticStockCode(code: string | null | undefined) {
  return normalizeDomesticStockCode(code);
}
