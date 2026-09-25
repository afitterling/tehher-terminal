// Anchor API logic (specs/14-relay-auth-and-anchoring.md, T3), independent of
// AWS so it can be unit-tested with in-memory stores.
//
// An agent periodically POSTs its audit chain head (seq, hash), signed with its
// host signing key. Records are written once to an S3 bucket with Object Lock,
// so a later rewrite of the local audit log no longer matches the anchors.
import { timingSafeEqual } from "node:crypto";
import { b64url, ed25519Key, ed25519Verify, sha256Hex } from "../../relay/src/crypto.ts";

export interface AnchorRecord {
  hostId: string;
  seq: number;
  hash: string;
  ts: string;
  pubkey: string;
  sig: string;
}

export interface Store {
  /** keyHash of the relay host row `host#<hostId>`, if any. */
  hostKeyHash(hostId: string): Promise<string | undefined>;
  /** Pinned anchor public key for the host, if any. */
  pinnedKey(hostId: string): Promise<string | undefined>;
  /** Pins the key if none is pinned yet; returns the key that is pinned now. */
  pinKey(hostId: string, pubkey: string): Promise<string>;
  /** Reads an anchor object. */
  get(key: string): Promise<AnchorRecord | undefined>;
  /** Writes an anchor object only if absent; false if it already existed. */
  putIfAbsent(key: string, rec: AnchorRecord): Promise<boolean>;
  /** Lists keys under prefix after startAfter, ascending. */
  list(prefix: string, startAfter: string, max: number): Promise<string[]>;
}

export interface Req {
  method: string;
  path: string; // e.g. /v1/anchors or /v1/anchors/<hostId>
  auth?: string;
  query: Record<string, string | undefined>;
  body?: string;
}
export interface Res {
  status: number;
  body: unknown;
}

// Host ids: the agent's random 16-char id, or a readable name the admin
// chose (e.g. "macbook-air-2031.local"). Always lowercase.
const HOST_RE = /^[a-z0-9][a-z0-9.-]{2,62}$/;
const KEY_RE = /^[0-9a-f]{64}$/;
const HASH_RE = /^[0-9a-f]{64}$/;
const TS_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?Z$/;
const MAX_FUTURE_MS = 10 * 60 * 1000;

export const anchorMessage = (r: Pick<AnchorRecord, "hostId" | "seq" | "hash" | "ts">) =>
  `termctl-anchor-v1\n${r.hostId}\n${r.seq}\n${r.hash}\n${r.ts}`;

export const objectKey = (hostId: string, seq: number) =>
  `anchors/${hostId}/${String(seq).padStart(20, "0")}.json`;

const err = (status: number, error: string, extra: Record<string, unknown> = {}): Res => ({
  status,
  body: { error, ...extra },
});

/** One structured log line per decision (CloudWatch metric filters use `evt`). */
export function log(evt: string, fields: Record<string, unknown>) {
  console.log(JSON.stringify({ evt, ...fields }));
}

/** Checks `Authorization: Termctl <hostId>:<hostKey>` against the relay host row. */
async function authenticate(store: Store, auth: string | undefined): Promise<string | Res> {
  const m = /^Termctl ([a-z0-9][a-z0-9.-]{2,62}):([0-9a-f]{64})$/.exec(auth ?? "");
  if (!m) return err(401, "missing or malformed Authorization header");
  const [, hostId, hostKey] = m;
  const want = await store.hostKeyHash(hostId);
  const got = sha256Hex(hostKey);
  if (!want || !KEY_RE.test(want) || !timingSafeEqual(Buffer.from(want), Buffer.from(got))) {
    log("anchor_auth_fail", { hostId });
    return err(401, "unknown host or wrong host key");
  }
  return hostId;
}

export async function handle(store: Store, req: Req, nowMs = Date.now()): Promise<Res> {
  const hostOrRes = await authenticate(store, req.auth);
  if (typeof hostOrRes !== "string") return hostOrRes;
  const hostId = hostOrRes;

  if (req.method === "POST" && req.path === "/v1/anchors") {
    let r: AnchorRecord;
    try {
      r = JSON.parse(req.body ?? "");
    } catch {
      return err(400, "body must be JSON");
    }
    if (r.hostId !== hostId) return err(403, "hostId does not match the authenticated host");
    if (!Number.isSafeInteger(r.seq) || r.seq < 1) return err(400, "seq must be a positive integer");
    if (typeof r.hash !== "string" || !HASH_RE.test(r.hash)) return err(400, "hash must be 64 hex chars");
    if (typeof r.ts !== "string" || !TS_RE.test(r.ts) || Number.isNaN(Date.parse(r.ts)))
      return err(400, "ts must be RFC3339 UTC");
    if (Date.parse(r.ts) > nowMs + MAX_FUTURE_MS) return err(400, "ts is in the future");
    const key = typeof r.pubkey === "string" ? ed25519Key(r.pubkey) : undefined;
    if (!key) return err(400, "pubkey must be a base64url Ed25519 public key");
    if (typeof r.sig !== "string" || !ed25519Verify(key, anchorMessage(r), r.sig)) {
      log("anchor_bad_sig", { hostId, seq: r.seq });
      return err(400, "signature does not verify");
    }
    // Trust on first use: the first valid anchor pins the host's key.
    const pinned = (await store.pinnedKey(hostId)) ?? (await store.pinKey(hostId, r.pubkey));
    if (!sameKey(pinned, r.pubkey)) {
      log("anchor_key_mismatch", { hostId, seq: r.seq });
      return err(403, "pubkey differs from the key pinned for this host");
    }
    const rec: AnchorRecord = { hostId, seq: r.seq, hash: r.hash, ts: r.ts, pubkey: r.pubkey, sig: r.sig };
    const okey = objectKey(hostId, r.seq);
    if (await store.putIfAbsent(okey, rec)) {
      log("anchor_ok", { hostId, seq: r.seq });
      return { status: 201, body: { key: okey } };
    }
    const existing = await store.get(okey);
    if (existing && existing.hash === r.hash) return { status: 200, body: { key: okey, existing: true } };
    // Same seq, different hash: the local chain was rewritten. Keep the
    // original (Object Lock) and report the conflict; this is evidence.
    log("anchor_conflict", { hostId, seq: r.seq, anchored: existing?.hash, presented: r.hash });
    return err(409, "a different hash is already anchored for this seq", { existing });
  }

  const m = /^\/v1\/anchors\/([a-z0-9][a-z0-9.-]{2,62})$/.exec(req.path);
  if (req.method === "GET" && m) {
    if (m[1] !== hostId) return err(403, "can only list your own anchors");
    const after = Number(req.query.after ?? "0");
    const limit = Math.min(Math.max(Number(req.query.limit ?? "100") || 100, 1), 500);
    if (!Number.isSafeInteger(after) || after < 0) return err(400, "after must be a non-negative integer");
    const prefix = `anchors/${hostId}/`;
    const keys = await store.list(prefix, after > 0 ? objectKey(hostId, after) : "", limit);
    const out: AnchorRecord[] = [];
    for (let i = 0; i < keys.length; i += 20) {
      const batch = await Promise.all(keys.slice(i, i + 20).map((k) => store.get(k)));
      for (const r of batch) if (r) out.push(r);
    }
    return { status: 200, body: out };
  }
  return err(404, "not found");
}

function sameKey(a: string, b: string) {
  const x = b64url(a);
  const y = b64url(b);
  return !!x && !!y && x.length === y.length && timingSafeEqual(x, y);
}

export { HOST_RE };
