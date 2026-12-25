/** Safe URL hostname extraction — malformed/empty links return "". */
export function hostnameFromOrigin(origin: string): string {
  try {
    return new URL(origin).hostname;
  } catch {
    return "";
  }
}
