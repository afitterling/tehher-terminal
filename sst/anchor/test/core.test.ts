// Run: node --test --experimental-strip-types test/*.test.ts
import { test } from "node:test";
import assert from "node:assert/strict";
import { createHash, generateKeyPairSync, sign } from "node:crypto";
import { anchorMessage, handle, objectKey, type AnchorRecord, type Store } from "../src/core.ts";

const host = "abcdefghij012345";
const hostKey = "ab".repeat(32);
const { publicKey, privateKey } = generateKeyPairSync("ed25519");
const pub = Buffer.from(publicKey.export({ format: "der", type: "spki" }).subarray(12)).toString("base64url");
const auth = `Termctl ${host}:${hostKey}`;

function memStore(): Store & { objects: Map<string, AnchorRecord> } {
  const objects = new Map<string, AnchorRecord>();
  let pinned: string | undefined;
  return {
    objects,
    async hostKeyHash(h) {
      return h === host ? createHash("sha256").update(hostKey).digest("hex") : undefined;
    },
    async pinnedKey() {
      return pinned;
    },
    async pinKey(_h, k) {
      pinned ??= k;
      return pinned;
    },
    async get(k) {
      return objects.get(k);
    },
    async putIfAbsent(k, r) {
      if (objects.has(k)) return false;
      objects.set(k, r);
      return true;
    },
    async list(prefix, after, max) {
      return [...objects.keys()].filter((k) => k.startsWith(prefix) && k > after).sort().slice(0, max);
    },
  };
}

function rec(seq: number, hash = "a".repeat(64), key = privateKey, pk = pub): AnchorRecord {
  const r = { hostId: host, seq, hash, ts: "2026-09-25T17:00:00Z", pubkey: pk, sig: "" };
  r.sig = sign(null, Buffer.from(anchorMessage(r)), key).toString("base64url");
  return r;
}
const post = (s: Store, body: unknown, a = auth) =>
  handle(s, { method: "POST", path: "/v1/anchors", auth: a, query: {}, body: JSON.stringify(body) }, Date.parse("2026-09-25T17:01:00Z"));

test("store, idempotent retry, conflict", async () => {
  const s = memStore();
  assert.equal((await post(s, rec(1))).status, 201);
  assert.equal((await post(s, rec(1))).status, 200); // same hash again
  const c = await post(s, rec(1, "b".repeat(64)));
  assert.equal(c.status, 409);
  assert.equal(s.objects.get(objectKey(host, 1))!.hash, "a".repeat(64)); // original kept
});

test("auth and validation", async () => {
  const s = memStore();
  assert.equal((await post(s, rec(1), "Termctl " + host + ":" + "cd".repeat(32))).status, 401);
  assert.equal((await post(s, rec(1), "")).status, 401);
  const bad = rec(2);
  bad.sig = rec(3).sig;
  assert.equal((await post(s, bad)).status, 400);
  assert.equal((await post(s, { ...rec(2), hostId: "zzzzzzzzzzzzzzzz" })).status, 403);
  const future = { ...rec(4), ts: "2027-01-01T00:00:00Z" };
  assert.equal((await post(s, future)).status, 400);
});

test("pubkey pinned on first use", async () => {
  const s = memStore();
  assert.equal((await post(s, rec(1))).status, 201);
  const other = generateKeyPairSync("ed25519");
  const opub = Buffer.from(other.publicKey.export({ format: "der", type: "spki" }).subarray(12)).toString("base64url");
  assert.equal((await post(s, rec(2, "c".repeat(64), other.privateKey, opub))).status, 403);
});

test("list ascending with after/limit", async () => {
  const s = memStore();
  for (const n of [1, 2, 10, 11]) await post(s, rec(n));
  const r = await handle(s, { method: "GET", path: `/v1/anchors/${host}`, auth, query: { after: "2", limit: "1" } });
  assert.equal(r.status, 200);
  assert.deepEqual((r.body as AnchorRecord[]).map((x) => x.seq), [10]);
  const all = await handle(s, { method: "GET", path: `/v1/anchors/${host}`, auth, query: {} });
  assert.deepEqual((all.body as AnchorRecord[]).map((x) => x.seq), [1, 2, 10, 11]);
  const other = await handle(s, { method: "GET", path: `/v1/anchors/zzzzzzzzzzzzzzzz`, auth, query: {} });
  assert.equal(other.status, 403);
});
