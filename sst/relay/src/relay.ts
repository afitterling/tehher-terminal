// termctl relay: lets a phone reach a termctl-agent from outside the LAN.
//
// The agent keeps one WebSocket open to this API ("agent" role). Clients
// connect with the agent's host id ("client" role). The relay only shuttles
// opaque bytes: clients run TLS *inside* these messages, terminated by the
// agent with its pinned self-signed certificate, so the relay (and AWS) never
// sees passwords, keystrokes or terminal output.
//
// Client auth (specs/14-relay-auth-and-anchoring.md, T1): the agent registers
// its Ed25519 signing key (`tpk`) and signs access tokens for its owner
// devices and guests. A client must present a valid, unexpired, unrevoked
// token for the host; otherwise the relay refuses with 401 before the agent
// ever sees a byte. The agent can revoke a subject with an `r` frame.
//
// Text frames (API Gateway frames are capped at 32 KB, so payloads are chunked
// by the endpoints). Data frames carry a per-direction sequence number (<seq>):
// API Gateway runs one Lambda per message concurrently, so delivery order is
// not guaranteed and the endpoints reorder. The relay forwards everything
// after the conn id as-is.
//   client -> relay   "d<seq> <base64>"                  data
//                     "p"                                keepalive (10 min idle cutoff)
//   relay  -> client  "d<seq> <base64>"                  data from the agent
//                     "c"                                agent gone / closed
//   relay  -> agent   "o<connId> <clientIp> <subject>"   a client connected
//                     "d<connId> <seq> <base64>"         data from a client
//                     "c<connId>"                        the client went away
//   agent  -> relay   "d<connId> <seq> <base64>"         data for a client
//                     "c<connId>"                        close that client
//                     "r<subject> <exp> <nbf>"           refuse subject's tokens with iat < nbf, until exp
//                     "p"                                keepalive
import { timingSafeEqual } from "node:crypto";
import {
  ApiGatewayManagementApiClient,
  DeleteConnectionCommand,
  GoneException,
  PostToConnectionCommand,
} from "@aws-sdk/client-apigatewaymanagementapi";
import { DynamoDBClient } from "@aws-sdk/client-dynamodb";
import {
  DeleteCommand,
  DynamoDBDocumentClient,
  GetCommand,
  PutCommand,
  UpdateCommand,
} from "@aws-sdk/lib-dynamodb";
import type { APIGatewayProxyWebsocketEventV2 } from "aws-lambda";
import { Resource } from "sst";
import { b64url, checkAccessToken, revocationApplies, sha256Hex } from "./crypto.ts";

type WsEvent = APIGatewayProxyWebsocketEventV2 & {
  queryStringParameters?: Record<string, string | undefined>;
  requestContext: APIGatewayProxyWebsocketEventV2["requestContext"] & {
    identity?: { sourceIp?: string };
  };
};

const db = DynamoDBDocumentClient.from(new DynamoDBClient({}));
const TABLE = Resource.RelayTable.name;
const mgmt = new ApiGatewayManagementApiClient({
  endpoint: Resource.Relay.managementEndpoint,
});

// Host ids: the agent's random 16-char id, or a readable name the admin
// chose (e.g. "macbook-air-2031.local"). Always lowercase.
const HOST_RE = /^[a-z0-9][a-z0-9.-]{2,62}$/;
const KEY_RE = /^[0-9a-f]{64}$/;
const SUBJECT_RE = /^(owner|guest):[A-Za-z0-9._-]{1,64}$/;
const CONN_TTL_SEC = 3 * 3600; // API Gateway cuts connections after 2 h
const MAX_REVOKE_SEC = 400 * 24 * 3600; // longest token life (365 d) + margin

const ok = { statusCode: 200 };
const deny = (code: number) => ({ statusCode: code });

/** One structured log line per security-relevant event (CloudWatch). */
function audit(evt: string, fields: Record<string, unknown>) {
  console.log(JSON.stringify({ evt, ...fields }));
}

interface ConnRow {
  pk: string;
  role: "agent" | "client";
  hostId: string;
  subject?: string;
  iat?: number;
  expires: number;
}
interface HostRow {
  pk: string;
  keyHash: string;
  agentConn?: string;
  tpk?: string;
}

// Per-container caches: every keystroke is a Lambda invocation, so avoid a
// DynamoDB read each time. Entries are short-lived and dropped on errors.
const connCache = new Map<string, { row: ConnRow; at: number }>();
const hostCache = new Map<string, { row: HostRow; at: number }>();
const CONN_CACHE_MS = 60_000;
const HOST_CACHE_MS = 10_000;

const now = () => Math.floor(Date.now() / 1000);

async function getConn(id: string): Promise<ConnRow | undefined> {
  const c = connCache.get(id);
  if (c && Date.now() - c.at < CONN_CACHE_MS) return c.row;
  const r = await db.send(new GetCommand({ TableName: TABLE, Key: { pk: `conn#${id}` } }));
  const row = r.Item as ConnRow | undefined;
  if (row) connCache.set(id, { row, at: Date.now() });
  return row;
}

async function getHost(hostId: string, fresh = false): Promise<HostRow | undefined> {
  const c = hostCache.get(hostId);
  if (!fresh && c && Date.now() - c.at < HOST_CACHE_MS) return c.row;
  const r = await db.send(new GetCommand({ TableName: TABLE, Key: { pk: `host#${hostId}` } }));
  const row = r.Item as HostRow | undefined;
  if (row) hostCache.set(hostId, { row, at: Date.now() });
  else hostCache.delete(hostId);
  return row;
}

/** Posts to a connection; returns false if it is gone. */
async function post(connId: string, data: string): Promise<boolean> {
  try {
    await mgmt.send(new PostToConnectionCommand({ ConnectionId: connId, Data: Buffer.from(data) }));
    return true;
  } catch (e) {
    if (e instanceof GoneException || (e as { name?: string }).name === "GoneException") return false;
    throw e;
  }
}

async function drop(connId: string) {
  try {
    await mgmt.send(new DeleteConnectionCommand({ ConnectionId: connId }));
  } catch {
    /* already gone */
  }
}

// Live client connections per host are kept in one item as a string set of
// "<subject> <iat> <connId>" members: cheap to maintain (ADD/DELETE on connect and
// disconnect) and enough to drop a revoked subject's connections or tell all
// clients that the agent went away.
const clientsKey = (hostId: string) => ({ pk: `clients#${hostId}` });

interface ClientRef {
  subject: string;
  iat: number;
  connId: string;
}
const member = (c: ClientRef) => `${c.subject} ${c.iat} ${c.connId}`;

async function addClient(c: ClientRef, hostId: string) {
  await db.send(
    new UpdateCommand({
      TableName: TABLE,
      Key: clientsKey(hostId),
      UpdateExpression: "ADD members :m SET expires = :e",
      ExpressionAttributeValues: { ":m": new Set([member(c)]), ":e": now() + CONN_TTL_SEC },
    }),
  );
}

async function removeClient(c: ClientRef, hostId: string) {
  await db
    .send(
      new UpdateCommand({
        TableName: TABLE,
        Key: clientsKey(hostId),
        UpdateExpression: "DELETE members :m",
        ExpressionAttributeValues: { ":m": new Set([member(c)]) },
      }),
    )
    .catch(() => {});
}

async function listClients(hostId: string): Promise<ClientRef[]> {
  const r = await db.send(new GetCommand({ TableName: TABLE, Key: clientsKey(hostId) }));
  const members = (r.Item?.members as Set<string> | undefined) ?? new Set<string>();
  return [...members].map((m) => {
    const [subject, iat, connId] = m.split(" ");
    return { subject, iat: Number(iat), connId };
  });
}

/**
 * A revocation refuses a subject's tokens issued before `nbf` (so the agent
 * can re-issue tokens after, e.g., a password reset) until it expires.
 */
async function isRevoked(hostId: string, subject: string, iat: number): Promise<boolean> {
  const r = await db.send(new GetCommand({ TableName: TABLE, Key: { pk: `rev#${hostId}#${subject}` } }));
  return revocationApplies(r.Item, iat, now());
}

export async function connect(event: WsEvent) {
  const connId = event.requestContext.connectionId;
  const q = event.queryStringParameters ?? {};
  const hostId = q.host ?? "";
  const ip = event.requestContext.identity?.sourceIp ?? "";
  if (!HOST_RE.test(hostId)) return deny(400);

  if (q.role === "agent") {
    const key = q.key ?? "";
    if (!KEY_RE.test(key)) return deny(400);
    const tpk = q.tpk;
    if (tpk !== undefined && b64url(tpk)?.length !== 32) return deny(400);
    const keyHash = sha256Hex(key);
    const host = await getHost(hostId, true);
    // First agent to use a host id claims it; later ones must hold the key.
    if (host && !timingSafeEqual(Buffer.from(host.keyHash), Buffer.from(keyHash))) {
      audit("agent_deny", { hostId, ip, reason: "host key mismatch" });
      return deny(403);
    }
    // The signing key is only (re)registered after the host key check passed.
    const item: Record<string, unknown> = { pk: `host#${hostId}`, keyHash, agentConn: connId, agentSince: now() };
    if (tpk) item.tpk = tpk;
    else if (host?.tpk) item.tpk = host.tpk;
    await db.send(new PutCommand({ TableName: TABLE, Item: item }));
    hostCache.delete(hostId);
    await db.send(
      new PutCommand({
        TableName: TABLE,
        Item: { pk: `conn#${connId}`, role: "agent", hostId, expires: now() + CONN_TTL_SEC },
      }),
    );
    if (host?.agentConn && host.agentConn !== connId) await drop(host.agentConn);
    audit("agent_connect", { hostId, ip, claimed: !host, signingKey: Boolean(item.tpk) });
    return ok;
  }

  if (q.role === "client") {
    const host = await getHost(hostId, true);
    if (!host?.agentConn) {
      audit("client_deny", { hostId, ip, reason: "unknown host or agent offline" });
      return deny(404);
    }
    const res = checkAccessToken(q.token ?? "", hostId, host.tpk, now());
    if (typeof res === "string") {
      audit("client_deny", { hostId, ip, reason: res });
      return deny(401);
    }
    if (await isRevoked(hostId, res.s, res.iat)) {
      audit("client_deny", { hostId, ip, subject: res.s, reason: "subject revoked" });
      return deny(401);
    }
    await db.send(
      new PutCommand({
        TableName: TABLE,
        Item: {
          pk: `conn#${connId}`,
          role: "client",
          hostId,
          subject: res.s,
          iat: res.iat,
          expires: now() + CONN_TTL_SEC,
        },
      }),
    );
    const ref = { subject: res.s, iat: res.iat, connId };
    await addClient(ref, hostId);
    if (!(await post(host.agentConn, `o${connId} ${ip} ${res.s}`))) {
      await removeClient(ref, hostId);
      audit("client_deny", { hostId, ip, subject: res.s, reason: "agent unreachable" });
      return deny(503);
    }
    audit("client_connect", { hostId, ip, subject: res.s, tokenExp: res.exp });
    return ok;
  }
  return deny(400);
}

export async function disconnect(event: WsEvent) {
  const connId = event.requestContext.connectionId;
  const conn = await getConn(connId);
  connCache.delete(connId);
  await db.send(new DeleteCommand({ TableName: TABLE, Key: { pk: `conn#${connId}` } }));
  if (!conn) return ok;
  if (conn.role === "client") {
    await removeClient({ subject: conn.subject ?? "", iat: conn.iat ?? 0, connId }, conn.hostId);
    const host = await getHost(conn.hostId);
    if (host?.agentConn) await post(host.agentConn, `c${connId}`);
    audit("client_disconnect", { hostId: conn.hostId, subject: conn.subject });
  } else {
    // Only clear the agent pointer if it is still this connection.
    const cleared = await db
      .send(
        new UpdateCommand({
          TableName: TABLE,
          Key: { pk: `host#${conn.hostId}` },
          UpdateExpression: "REMOVE agentConn",
          ConditionExpression: "agentConn = :c",
          ExpressionAttributeValues: { ":c": connId },
        }),
      )
      .then(() => true)
      .catch(() => false);
    hostCache.delete(conn.hostId);
    if (cleared) {
      // Tell connected clients right away instead of on their next send.
      for (const c of await listClients(conn.hostId)) {
        await post(c.connId, "c");
        await drop(c.connId);
      }
    }
    audit("agent_disconnect", { hostId: conn.hostId });
  }
  return ok;
}

async function revoke(hostId: string, subject: string, exp: number, nbf: number | undefined) {
  const cap = now() + MAX_REVOKE_SEC;
  const item: Record<string, unknown> = { pk: `rev#${hostId}#${subject}`, expires: Math.min(exp, cap), at: now() };
  if (nbf !== undefined) item.nbf = nbf; // absent = refuse every token of the subject
  await db.send(new PutCommand({ TableName: TABLE, Item: item }));
  const limit = nbf ?? Infinity;
  let dropped = 0;
  for (const c of await listClients(hostId)) {
    if (c.subject !== subject || !(c.iat < limit)) continue;
    await post(c.connId, "c");
    await drop(c.connId);
    await removeClient(c, hostId);
    connCache.delete(c.connId);
    dropped++;
  }
  audit("revoke", { hostId, subject, exp, nbf: nbf ?? null, dropped });
}

export async function message(event: WsEvent) {
  const connId = event.requestContext.connectionId;
  const body = event.body ?? "";
  if (body === "p" || body === "") return ok;

  const conn = await getConn(connId);
  if (!conn) {
    await drop(connId);
    return ok;
  }

  if (conn.role === "client") {
    if (body[0] !== "d") return ok;
    let host = await getHost(conn.hostId);
    const frame = `d${connId} ${body.slice(1)}`;
    if (host?.agentConn && (await post(host.agentConn, frame))) return ok;
    // Cached agent connection may be stale (agent reconnected): retry fresh.
    host = await getHost(conn.hostId, true);
    if (host?.agentConn && (await post(host.agentConn, frame))) return ok;
    await post(connId, "c");
    await drop(connId);
    return ok;
  }

  // From the agent.
  const kind = body[0];
  if (kind === "r") {
    const [subject, expStr, nbfStr] = body.slice(1).split(" ");
    const exp = Number(expStr);
    const nbf = nbfStr === undefined || nbfStr === "" ? undefined : Number(nbfStr);
    if (
      SUBJECT_RE.test(subject ?? "") &&
      Number.isInteger(exp) &&
      exp > now() &&
      (nbf === undefined || Number.isInteger(nbf))
    ) {
      await revoke(conn.hostId, subject, exp, nbf);
    }
    return ok;
  }
  // Address a client, which must belong to this host.
  const sp = body.indexOf(" ");
  const target = kind === "d" ? body.slice(1, sp) : body.slice(1);
  if ((kind !== "d" && kind !== "c") || !target || (kind === "d" && sp < 0)) return ok;
  const client = await getConn(target);
  if (!client || client.role !== "client" || client.hostId !== conn.hostId) return ok;
  if (kind === "c") {
    await drop(target);
    return ok;
  }
  if (!(await post(target, `d${body.slice(sp + 1)}`))) {
    connCache.delete(target);
    await post(connId, `c${target}`);
  }
  return ok;
}
