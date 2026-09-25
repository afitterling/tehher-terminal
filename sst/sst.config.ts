/// <reference path="./.sst/platform/config.d.ts" />

export default $config({
  app(input) {
    return {
      name: "tether",
      removal: input?.stage === "production" ? "retain" : "remove",
      protect: ["production"].includes(input?.stage),
      home: "aws",
      providers: {
        aws: {
          region: "us-east-1",
        },
      },
    };
  },
  async run() {
    // Tether marketing site — Remix on AWS, deployed with SST.
    const site = new sst.aws.Remix("Marketing", {
      path: "marketing",
      // A friendly default; swap in your real domain when ready.
      // domain: {
      //   name: "tether.app",
      //   redirects: ["www.tether.app"],
      // },
    });

    // termctl relay — reach a termctl-agent from outside the LAN. The agent
    // dials out to this WebSocket API; clients connect with the host id. The
    // relay only forwards end-to-end TLS bytes (see relay/src/relay.ts).
    // Frankfurt for latency from Germany.
    const frankfurt = new aws.Provider("Frankfurt", { region: "eu-central-1" });

    const relayTable = new sst.aws.Dynamo(
      "RelayTable",
      {
        fields: { pk: "string" },
        primaryIndex: { hashKey: "pk" },
        ttl: "expires",
      },
      { provider: frankfurt },
    );

    const relay = new sst.aws.ApiGatewayWebSocket(
      "Relay",
      {
        transform: {
          stage: (args) => {
            // Cap abuse cost: every message is a Lambda invocation.
            args.defaultRouteSettings = {
              throttlingBurstLimit: 400,
              throttlingRateLimit: 200,
            };
          },
        },
      },
      { provider: frankfurt },
    );
    const handler = (fn: string) => ({
      handler: `relay/src/relay.${fn}`,
      link: [relayTable, relay],
      memory: "256 MB" as const,
      timeout: "10 seconds" as const,
      architecture: "arm64" as const,
    });
    // $connect gets its own Function so the alarm below can use its log group.
    const relayConnectFn = new sst.aws.Function("RelayConnect", handler("connect"), { provider: frankfurt });
    relay.route("$connect", relayConnectFn.arn);
    relay.route("$disconnect", handler("disconnect"));
    relay.route("$default", handler("message"));

    // Audit anchoring (specs/14): agents POST signed audit chain heads; they
    // are written once to a bucket with Object Lock so a later rewrite of an
    // agent's local audit log is detectable.
    //  - production: COMPLIANCE mode, 365 days (nobody, not even root, can
    //    delete or shorten it until it expires).
    //  - other stages: GOVERNANCE mode, 1 day, so dev stages can be removed
    //    (privileged users can bypass governance retention).
    const isProd = $app.stage === "production";
    const anchorRetention = isProd
      ? { mode: "COMPLIANCE", days: 365 }
      : { mode: "GOVERNANCE", days: 1 };

    const anchorBucket = new sst.aws.Bucket(
      "AnchorBucket",
      {
        versioning: true, // required by Object Lock
        transform: {
          bucket: (args) => {
            args.objectLockEnabled = true;
            // A locked bucket can't be force-emptied; never try in prod.
            args.forceDestroy = !isProd;
          },
        },
      },
      { provider: frankfurt },
    );
    new aws.s3.BucketObjectLockConfigurationV2(
      "AnchorBucketLock",
      {
        bucket: anchorBucket.name,
        objectLockEnabled: "Enabled",
        rule: {
          defaultRetention: {
            mode: anchorRetention.mode,
            days: anchorRetention.days,
          },
        },
      },
      { provider: frankfurt },
    );
    new aws.s3.BucketServerSideEncryptionConfigurationV2(
      "AnchorBucketSse",
      {
        bucket: anchorBucket.name,
        rules: [
          { applyServerSideEncryptionByDefault: { sseAlgorithm: "AES256" } },
        ],
      },
      { provider: frankfurt },
    );

    const anchorApi = new sst.aws.ApiGatewayV2(
      "AnchorApi",
      {
        transform: {
          stage: (args) => {
            args.defaultRouteSettings = {
              throttlingBurstLimit: 50,
              throttlingRateLimit: 20,
            };
          },
        },
      },
      { provider: frankfurt },
    );
    const anchorHandler = {
      handler: "anchor/src/anchor.handler",
      link: [relayTable, anchorBucket],
      memory: "256 MB" as const,
      timeout: "30 seconds" as const,
      architecture: "arm64" as const,
    };
    const anchorFn = new sst.aws.Function("AnchorHandler", anchorHandler, { provider: frankfurt });
    anchorApi.route("POST /v1/anchors", anchorFn.arn);
    anchorApi.route("GET /v1/anchors/{hostId}", anchorFn.arn);

    // Alarms on the structured JSON logs (relay/src/relay.ts, anchor/src/core.ts).
    // The SNS topic has no subscription yet: subscribe an email/app later.
    const alerts = new aws.sns.Topic("TermctlAlerts", {}, { provider: frankfurt });
    const alarmOn = (
      name: string,
      logGroup: $util.Input<string>,
      pattern: string,
      threshold: number,
      description: string,
    ) => {
      const metricName = `${name}Count`;
      new aws.cloudwatch.LogMetricFilter(
        `${name}Filter`,
        {
          logGroupName: logGroup,
          pattern,
          metricTransformation: {
            name: metricName,
            namespace: "Termctl",
            value: "1",
            defaultValue: "0",
          },
        },
        { provider: frankfurt },
      );
      new aws.cloudwatch.MetricAlarm(
        `${name}Alarm`,
        {
          alarmDescription: description,
          namespace: "Termctl",
          metricName,
          statistic: "Sum",
          period: 300,
          evaluationPeriods: 1,
          threshold,
          comparisonOperator: "GreaterThanOrEqualToThreshold",
          treatMissingData: "notBreaching",
          alarmActions: [alerts.arn],
        },
        { provider: frankfurt },
      );
    };
    alarmOn(
      "RelayDenySpike",
      // SST names log groups with their own random suffix: use the node.
      relayConnectFn.nodes.logGroup.apply((l) => l!.name),
      '{ $.evt = "client_deny" }',
      50,
      "Many relay client connections refused in 5 minutes (token scanning or a revoked device retrying).",
    );
    alarmOn(
      "AnchorConflict",
      anchorFn.nodes.logGroup.apply((l) => l!.name),
      '{ $.evt = "anchor_conflict" }',
      1,
      "An agent presented a different audit hash for an already anchored seq: its local audit log was rewritten.",
    );

    return {
      url: site.url,
      relay: relay.url,
      anchor: anchorApi.url,
      alerts: alerts.arn,
    };
  },
});
