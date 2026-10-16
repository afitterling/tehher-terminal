// Shared crypto helpers for the relay and the anchor API
// (specs/14-relay-auth-and-anchoring.md).
import { createHash, createPublicKey, verify, type KeyObject } from "node:crypto";

export const sha256Hex = (s: string) => createHash("sha256").update(s).digest("hex");

/** Decodes unpadded (or padded) base64url; returns undefined on bad input. */
export function b64url(s: string): Buffer | undefined {
  if (!/^[A-Za-z0-9_-]*={0,2}$/.test(s)) return undefined;
  return Buffer.from(s.replace(/=+$/, ""), "base64url");
}

// DER SubjectPublicKeyInfo prefix for a raw 32-byte Ed25519 public key.
const ED25519_SPKI_PREFIX = Buffer.from("302a300506032b6570032100", "hex");

/** Parses a base64url 32-byte Ed25519 public key. */
export function ed25519Key(pubB64: string): KeyObject | undefined {
  const raw = b64url(pubB64);
  if (!raw || raw.length !== 32) return undefined;
  try {
    return createPublicKey({ key: Buffer.concat([ED25519_SPKI_PREFIX, raw]), format: "der", type: "spki" });
  } catch {
    return undefined;
  }
}

/** Verifies an Ed25519 signature (base64url) over msg. */
export function ed25519Verify(key: KeyObject, msg: string | Buffer, sigB64: string): boolean {
  const sig = b64url(sigB64);
  if (!sig || sig.length !== 64) return false;
  try {
    return verify(null, typeof msg === "string" ? Buffer.from(msg) : msg, key, sig);
  } catch {
    return false;
  }
}

export interface AccessPayload {
  v: 1;
  h: string;
  s: string;
  iat: number;
  exp: number;
  n: string;
}

// Tolerated clock skew for `iat` in the future.
const IAT_SKEW_SEC = 300;

const SUBJECT_RE = /^(owner|guest):[A-Za-z0-9._-]{1,64}$/;

/**
 * Checks a relay access token `<payloadB64>.<sigB64>` against the host's
 * public key. Returns the payload, or a reason string on failure.
 */
export function checkAccessToken(
  token: string,
  hostId: string,
  pubB64: string | undefined,
  nowSec: number,
): AccessPayload | string {
  if (!pubB64) return "host has no signing key (agent too old or never connected)";
  const key = ed25519Key(pubB64);
  if (!key) return "host signing key invalid";
  const dot = token.indexOf(".");
  if (dot <= 0 || token.length > 2048) return "malformed token";
  const payloadB64 = token.slice(0, dot);
  const sigB64 = token.slice(dot + 1);
  if (!ed25519Verify(key, "termctl-relay-access-v1." + payloadB64, sigB64)) return "bad signature";
  let p: AccessPayload;
  try {
    const raw = b64url(payloadB64);
    if (!raw) return "malformed payload";
    p = JSON.parse(raw.toString("utf8"));
  } catch {
    return "malformed payload";
  }
  if (p.v !== 1) return "unsupported token version";
  if (p.h !== hostId) return "token is for another host";
  if (typeof p.exp !== "number" || p.exp <= nowSec) return "token expired";
  if (typeof p.iat !== "number" || !Number.isFinite(p.iat)) return "token has no iat";
  if (p.iat > nowSec + IAT_SKEW_SEC) return "token issued in the future";
  if (typeof p.s !== "string" || !SUBJECT_RE.test(p.s)) return "bad subject";
  return p;
}

/**
 * Whether a stored revocation (`rev#<host>#<subject>` item with TTL `expires`
 * and optional `nbf`) refuses a token issued at `iat`. A missing `nbf` means
 * every token of the subject is refused until the revocation expires.
 */
export function revocationApplies(
  item: { expires?: unknown; nbf?: unknown } | undefined,
  iat: number,
  nowSec: number,
): boolean {
  if (!item) return false;
  if (!(typeof item.expires === "number" && item.expires > nowSec)) return false; // TTL deletion is lazy
  const nbf = typeof item.nbf === "number" ? item.nbf : Infinity;
  return iat < nbf;
}
