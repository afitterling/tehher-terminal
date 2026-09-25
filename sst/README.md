# Tether — marketing site (SST + AWS)

**Control your computer from everywhere.** Tether puts a real AI agent on your
machine and a remote in your pocket — drive it by call, text, or tap, over your
local network when you're close and an encrypted cloud relay when you're not.
Multi-device, synced everywhere, with serious security: blast boundaries,
break-out containment, auto-shutdown, auto-reconnect, and a full audit trail.

This folder is the SST app that builds and deploys the marketing webpage
(a Remix v2 + Vite + Tailwind v4 site).

## Structure

```
sst/
├── sst.config.ts        # SST app — deploys the Remix site to AWS
├── package.json         # workspace root (sst CLI + scripts)
└── marketing/           # the Remix marketing webpage
    ├── app/
    │   ├── root.tsx
    │   ├── tailwind.css
    │   └── routes/_index.tsx   # the landing page + popup
    ├── vite.config.ts
    └── package.json
```

## Develop

```bash
npm install            # install workspace deps
npm run dev            # sst dev  (live AWS dev environment)

# or just the web app locally, no AWS:
cd marketing && npm run dev
```

## Deploy

```bash
npx sst deploy --stage dev          # dev stage (what we deployed)
npm run deploy:prod                 # production stage
npx sst remove --stage dev          # tear it down
```

Requires AWS credentials in your environment (`aws sts get-caller-identity`
should succeed). Region defaults to `us-east-1` — change it in `sst.config.ts`.

To attach a custom domain, uncomment the `domain` block in `sst.config.ts`.
