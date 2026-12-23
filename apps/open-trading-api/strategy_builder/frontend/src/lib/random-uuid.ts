/**
 * 공용 safe-crypto 정본 위임 — LAN HTTP(비보안 문맥)에서도 RFC 4122 v4 UUID 와
 * SHA-256 을 안전하게 제공한다.
 */
export {
  safeRandomUUID,
  safeRandomUUID as randomUUID,
  sha256Hex,
  sha256Bytes,
  sha256PureBytes,
} from "@/generated/frontend-shared/utils/safe-crypto";
