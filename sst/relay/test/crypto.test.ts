// Run: node --test --experimental-strip-types test/*.test.ts
import { test } from "node:test";
import assert from "node:assert/strict";
import { generateKeyPairSync, sign } from "node:crypto";
import { checkAccessToken, ed25519Key, ed25519Verify, revocationApplies } from "../src/crypto.ts";

const { publicKey, privateKey } = generateKeyPairSync("ed25519");
const rawPub = publicKey.export({ format: "der", type: "spki" }).subarray(12);
const pubB64 = Buffer.from(rawPub).toString("base64url");
const host = "abcdefghij012345";

function mint(payload: object, key = privateKey): string {
  const p = Buffer.from(JSON.stringify(payload)).toString("base64url");
  const sig = sign(null, Buffer.from("termctl-relay-access-v1." + p), key).toString("base64url");
  return `${p}.${sig}`;
}
const now = 1_800_000_000;
const good = { v: 1, h: host, s: "guest:bob", iat: now - 10, exp: now + 60, n: "0011223344556677" };

test("valid token", () => {
  const r = checkAccessToken(mint(good), host, pubB64, now);
  assert.equal(typeof r, "object");
  assert.equal((r as { s: string }).s, "guest:bob");
});

test("rejections", () => {
  const other = generateKeyPairSync("ed25519").privateKey;
  const cases: [string, string | undefined, string][] = [
    [mint({ ...good, exp: now - 1 }), pubB64, "token expired"],
    [mint({ ...good, h: "zzzzzzzzzzzzzzzz" }), pubB64, "token is for another host"],
    [mint(good, other), pubB64, "bad signature"],
    [mint({ ...good, s: "root" }), pubB64, "bad subject"],
    [mint({ ...good, v: 2 }), pubB64, "unsupported token version"],
    [mint(good), undefined, "host has no signing key (agent too old or never connected)"],
    ["garbage", pubB64, "malformed token"],
    [mint({ v: 1, h: host, s: "guest:bob", exp: now + 60, n: "00" }), pubB64, "token has no iat"],
    [mint({ ...good, iat: now + 3600 }), pubB64, "token issued in the future"],
  ];
  for (const [tok, key, want] of cases) assert.equal(checkAccessToken(tok, host, key, now), want);
  // Tampered payload with the original signature.
  const [p, s] = mint(good).split(".");
  const forged = Buffer.from(JSON.stringify({ ...good, s: "owner:x" })).toString("base64url");
  assert.equal(checkAccessToken(`${forged}.${s}`, host, pubB64, now), "bad signature");
  assert.ok(p);
});

test("anchor-style signature", () => {
  const msg = `termctl-anchor-v1\n${host}\n42\n${"a".repeat(64)}\n2026-09-25T17:00:00Z`;
  const sig = sign(null, Buffer.from(msg), privateKey).toString("base64url");
  const key = ed25519Key(pubB64)!;
  assert.ok(ed25519Verify(key, msg, sig));
  assert.ok(!ed25519Verify(key, msg + "x", sig));
});

test("revocation with nbf", () => {
  assert.equal(revocationApplies(undefined, now, now), false);
  assert.equal(revocationApplies({ expires: now + 10 }, now, now), true); // no nbf: refuse all
  assert.equal(revocationApplies({ expires: now + 10, nbf: now }, now - 1, now), true); // old token
  assert.equal(revocationApplies({ expires: now + 10, nbf: now }, now, now), false); // re-issued
  assert.equal(revocationApplies({ expires: now - 1, nbf: now }, now - 5, now), false); // expired
});
