// Anchor API Lambda (HTTP API v2): AWS bindings for core.ts.
//   POST /v1/anchors                 store a signed audit chain head
//   GET  /v1/anchors/{hostId}        list anchored heads (ascending)
import { DynamoDBClient } from "@aws-sdk/client-dynamodb";
import { DynamoDBDocumentClient, GetCommand, PutCommand } from "@aws-sdk/lib-dynamodb";
import { GetObjectCommand, ListObjectsV2Command, PutObjectCommand, S3Client } from "@aws-sdk/client-s3";
import type { APIGatewayProxyEventV2, APIGatewayProxyResultV2 } from "aws-lambda";
import { Resource } from "sst";
import { handle, type AnchorRecord, type Store } from "./core.ts";

const db = DynamoDBDocumentClient.from(new DynamoDBClient({}));
const s3 = new S3Client({});
const TABLE = Resource.RelayTable.name;
const BUCKET = Resource.AnchorBucket.name;

const store: Store = {
  async hostKeyHash(hostId) {
    const r = await db.send(new GetCommand({ TableName: TABLE, Key: { pk: `host#${hostId}` } }));
    return r.Item?.keyHash as string | undefined;
  },
  async pinnedKey(hostId) {
    const r = await db.send(new GetCommand({ TableName: TABLE, Key: { pk: `anchorkey#${hostId}` } }));
    return r.Item?.pubkey as string | undefined;
  },
  async pinKey(hostId, pubkey) {
    try {
      await db.send(
        new PutCommand({
          TableName: TABLE,
          Item: { pk: `anchorkey#${hostId}`, pubkey, pinnedAt: Math.floor(Date.now() / 1000) },
          ConditionExpression: "attribute_not_exists(pk)",
        }),
      );
      return pubkey;
    } catch {
      // Lost a race: someone pinned first; return what is pinned.
      return (await this.pinnedKey(hostId)) ?? "";
    }
  },
  async get(key) {
    try {
      const r = await s3.send(new GetObjectCommand({ Bucket: BUCKET, Key: key }));
      return JSON.parse(await r.Body!.transformToString()) as AnchorRecord;
    } catch (e) {
      if ((e as { name?: string }).name === "NoSuchKey") return undefined;
      throw e;
    }
  },
  async putIfAbsent(key, rec) {
    try {
      await s3.send(
        new PutObjectCommand({
          Bucket: BUCKET,
          Key: key,
          Body: JSON.stringify(rec),
          ContentType: "application/json",
          IfNoneMatch: "*", // S3 conditional write: never replace an anchor
          ChecksumAlgorithm: "SHA256", // Object Lock requires an integrity checksum
        }),
      );
      return true;
    } catch (e) {
      const status = (e as { $metadata?: { httpStatusCode?: number } }).$metadata?.httpStatusCode;
      if (status === 412 || status === 409) return false;
      throw e;
    }
  },
  async list(prefix, startAfter, max) {
    const r = await s3.send(
      new ListObjectsV2Command({ Bucket: BUCKET, Prefix: prefix, StartAfter: startAfter || undefined, MaxKeys: max }),
    );
    return (r.Contents ?? []).map((o) => o.Key!).filter(Boolean);
  },
};

export async function handler(event: APIGatewayProxyEventV2): Promise<APIGatewayProxyResultV2> {
  const res = await handle(store, {
    method: event.requestContext.http.method,
    path: event.rawPath,
    auth: event.headers?.authorization,
    query: event.queryStringParameters ?? {},
    body: event.isBase64Encoded && event.body ? Buffer.from(event.body, "base64").toString("utf8") : event.body,
  });
  return {
    statusCode: res.status,
    headers: { "content-type": "application/json" },
    body: JSON.stringify(res.body),
  };
}
