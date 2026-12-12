/**
 * 보안 문맥이 아닌 HTTP(LAN 모드)에서는 `crypto.randomUUID`가 없다. 있으면 그것을 쓰고,
 * 없으면 `getRandomValues`(HTTP에서도 제공되는 CSPRNG)로 RFC 4122 v4 UUID를 만든다.
 * `Math.random`은 쓰지 않는다 — CSPRNG가 없으면 예외로 멈춘다.
 */
export function randomUUID(): string {
  const cryptoApi = globalThis.crypto;
  if (typeof cryptoApi?.randomUUID === "function") return cryptoApi.randomUUID();
  if (typeof cryptoApi?.getRandomValues !== "function") {
    throw new Error("보안 난수(crypto.getRandomValues)를 사용할 수 없습니다");
  }
  const bytes = cryptoApi.getRandomValues(new Uint8Array(16));
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
}
