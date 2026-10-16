import type { MetaFunction } from "@remix-run/node";
import { useEffect, useState } from "react";

export const meta: MetaFunction = () => {
  return [
    { title: "Tether — Control your computer from everywhere" },
    {
      name: "description",
      content:
        "Tether puts an AI agent on your machine and a remote in your pocket. Drive your computer by call, text, or tap — over your local network or the cloud. Synced across every device.",
    },
    { property: "og:title", content: "Tether — Control your computer from everywhere" },
    {
      property: "og:description",
      content:
        "An AI agent on your computer. A remote in your pocket. Local-network fast, cloud-relay everywhere, synced across all your devices.",
    },
  ];
};

const features = [
  {
    title: "Local network, instant",
    body: "On the same Wi-Fi? Tether talks straight to your machine over LAN — no round-trip to the cloud, no lag. Private by default.",
    icon: "lan",
  },
  {
    title: "Cloud relay, everywhere",
    body: "Off the network? A secure relay on AWS (deployed with SST) bridges your phone to your computer from anywhere on earth.",
    icon: "cloud",
  },
  {
    title: "Synced across devices",
    body: "Phone, tablet, laptop, watch. Pick up a session on one, finish it on another. State follows you everywhere.",
    icon: "sync",
  },
  {
    title: "Call, text, or tap",
    body: "Phone the bot and talk it through a task. Text it a command. Or drive it from the app. However you reach out, it answers.",
    icon: "chat",
  },
  {
    title: "A real AI agent",
    body: "Not a screen-share or a dumb SSH pipe. Tether runs an agent that understands intent, runs commands, and reports back.",
    icon: "spark",
  },
  {
    title: "Real-time, together",
    body: "Pair-program with the agent and your whole team at once. Everyone sees the same session live — every command, every reply, as it happens.",
    icon: "users",
  },
];

const security = [
  {
    title: "Blast boundaries",
    body: "Every session runs inside a tight, declared boundary — which paths, which commands, which network. A mistake can't reach past the box you drew.",
    icon: "shield",
  },
  {
    title: "Break-out contained",
    body: "Sandboxed execution — no SSH, no shell back-door. If something tries to break out of its scope, it's stopped cold and you're alerted instantly.",
    icon: "lock",
  },
  {
    title: "Auto-shutdown",
    body: "Idle too long, or something looks wrong? Sessions shut themselves down automatically. One tap on your phone kills everything, everywhere.",
    icon: "power",
  },
  {
    title: "Auto-reconnect",
    body: "Walk out the door and your LAN session hands off to the cloud relay seamlessly. Drops, roaming, dead spots — it stitches the session back together.",
    icon: "reconnect",
  },
  {
    title: "Audit trail of everything",
    body: "Every request, command, and result is signed and logged — who, what, when, from which device. Replay any session, export the whole history.",
    icon: "scroll",
  },
  {
    title: "Encrypted & paired",
    body: "End-to-end encrypted sessions with explicit device pairing. Only the devices you've paired can ever reach your machine.",
    icon: "key",
  },
];

const steps = [
  {
    n: "01",
    title: "Install the agent",
    body: "Drop the Tether daemon on your computer. It registers on your local network and your private cloud relay.",
  },
  {
    n: "02",
    title: "Pair your phone",
    body: "Scan once to pair. Your devices share an encrypted keychain — no passwords, no re-auth.",
  },
  {
    n: "03",
    title: "Control from anywhere",
    body: "Call, text, or tap. LAN when you're close, cloud when you're not. Your AI does the rest and syncs the result everywhere.",
  },
];

function Icon({ name }: { name: string }) {
  const common = {
    width: 22,
    height: 22,
    viewBox: "0 0 24 24",
    fill: "none",
    stroke: "currentColor",
    strokeWidth: 1.6,
    strokeLinecap: "round" as const,
    strokeLinejoin: "round" as const,
  };
  switch (name) {
    case "lan":
      return (
        <svg {...common}>
          <rect x="9" y="3" width="6" height="5" rx="1" />
          <rect x="3" y="16" width="6" height="5" rx="1" />
          <rect x="15" y="16" width="6" height="5" rx="1" />
          <path d="M12 8v4M6 16v-2h12v2M12 12v2" />
        </svg>
      );
    case "cloud":
      return (
        <svg {...common}>
          <path d="M17.5 19a4.5 4.5 0 0 0 .3-9 6 6 0 0 0-11.6 1.5A3.5 3.5 0 0 0 6.5 19z" />
          <path d="M12 12v5M9.5 14.5 12 12l2.5 2.5" />
        </svg>
      );
    case "sync":
      return (
        <svg {...common}>
          <path d="M3 12a9 9 0 0 1 15-6.7L21 8" />
          <path d="M21 3v5h-5" />
          <path d="M21 12a9 9 0 0 1-15 6.7L3 16" />
          <path d="M3 21v-5h5" />
        </svg>
      );
    case "chat":
      return (
        <svg {...common}>
          <path d="M21 15a2 2 0 0 1-2 2H8l-5 4V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2z" />
          <path d="M8 9h8M8 13h5" />
        </svg>
      );
    case "spark":
      return (
        <svg {...common}>
          <path d="M12 3v6M12 15v6M3 12h6M15 12h6" />
          <path d="m6 6 3 3M15 15l3 3M18 6l-3 3M9 15l-3 3" />
        </svg>
      );
    case "shield":
      return (
        <svg {...common}>
          <path d="M12 3 4 6v6c0 5 3.4 7.7 8 9 4.6-1.3 8-4 8-9V6z" />
          <path d="m9 12 2 2 4-4" />
        </svg>
      );
    case "users":
      return (
        <svg {...common}>
          <circle cx="9" cy="8" r="3" />
          <path d="M3 20a6 6 0 0 1 12 0" />
          <path d="M16 5.5a3 3 0 0 1 0 5M21 20a6 6 0 0 0-4-5.6" />
        </svg>
      );
    case "lock":
      return (
        <svg {...common}>
          <rect x="4" y="11" width="16" height="9" rx="2" />
          <path d="M8 11V8a4 4 0 0 1 8 0v3M12 15v2" />
        </svg>
      );
    case "power":
      return (
        <svg {...common}>
          <path d="M12 4v7" />
          <path d="M7.5 7a7 7 0 1 0 9 0" />
        </svg>
      );
    case "reconnect":
      return (
        <svg {...common}>
          <path d="M21 3v6h-6" />
          <path d="M3 12a9 9 0 0 1 15.3-6.4L21 8" />
          <path d="M3 21v-6h6" />
          <path d="M21 12a9 9 0 0 1-15.3 6.4L3 16" />
        </svg>
      );
    case "scroll":
      return (
        <svg {...common}>
          <path d="M5 4h11a2 2 0 0 1 2 2v12a2 2 0 0 0 2 2H8a2 2 0 0 1-2-2V6a2 2 0 0 0-2-2z" />
          <path d="M9 8h6M9 12h6M9 16h3" />
        </svg>
      );
    case "key":
      return (
        <svg {...common}>
          <circle cx="8" cy="8" r="4" />
          <path d="m11 11 7 7M16 16l2-2M18 18l2-2" />
        </svg>
      );
    default:
      return null;
  }
}

export default function Index() {
  return (
    <div className="relative min-h-screen overflow-x-clip font-sans">
      <Popup />
      {/* ambient background */}
      <div className="pointer-events-none fixed inset-0 -z-10">
        <div className="absolute inset-0 grid-bg" />
        <div className="absolute left-1/2 top-[-12rem] h-[34rem] w-[60rem] -translate-x-1/2 rounded-full bg-[radial-gradient(ellipse_at_center,rgba(56,249,200,0.22),transparent_60%)] blur-2xl" />
        <div className="absolute right-[-10rem] top-[20rem] h-[28rem] w-[28rem] rounded-full bg-[radial-gradient(circle,rgba(139,123,255,0.16),transparent_60%)] blur-2xl" />
      </div>

      {/* nav */}
      <header className="sticky top-0 z-50">
        <div className="mx-auto max-w-6xl px-6">
          <nav className="mt-4 flex items-center justify-between rounded-2xl glass px-4 py-3">
            <a href="#top" className="flex items-center gap-2.5">
              <Logo />
              <span className="text-[15px] font-semibold tracking-tight">Tether</span>
            </a>
            <div className="hidden items-center gap-8 text-sm text-white/65 md:flex">
              <a className="transition hover:text-white" href="#how">How it works</a>
              <a className="transition hover:text-white" href="#features">Features</a>
              <a className="transition hover:text-white" href="#security">Security</a>
              <a className="transition hover:text-white" href="#arch">Architecture</a>
            </div>
            <a
              href="#cta"
              className="rounded-xl bg-white px-4 py-2 text-sm font-semibold text-ink transition hover:bg-mint"
            >
              Get early access
            </a>
          </nav>
        </div>
      </header>

      <main id="top">
        {/* hero */}
        <section className="mx-auto grid max-w-6xl items-center gap-12 px-6 pb-10 pt-16 md:grid-cols-[1.1fr_0.9fr] md:pt-24">
          <div className="animate-rise">
            <span className="inline-flex items-center gap-2 rounded-full glass px-3 py-1 text-xs font-medium text-white/75">
              <span className="h-1.5 w-1.5 rounded-full bg-mint shadow-[0_0_12px_2px_rgba(56,249,200,0.8)]" />
              Local-first · cloud-everywhere · synced
            </span>
            <h1 className="mt-5 text-balance text-5xl font-extrabold leading-[1.02] tracking-tight md:text-6xl">
              Control your computer{" "}
              <span className="text-gradient">from everywhere.</span>
            </h1>
            <p className="mt-5 max-w-xl text-pretty text-lg leading-relaxed text-white/65">
              Tether puts a real AI agent on your machine and a remote in your
              pocket. <strong className="font-semibold text-white/90">Call it, text it, or tap</strong> —
              over your local network when you're close, over the cloud when
              you're not. Every device stays in sync.
            </p>
            <div className="mt-8 flex flex-wrap items-center gap-3">
              <a
                href="#cta"
                className="glow rounded-xl bg-mint px-5 py-3 text-sm font-semibold text-ink transition hover:brightness-110"
              >
                Get early access
              </a>
              <a
                href="#how"
                className="rounded-xl glass px-5 py-3 text-sm font-semibold text-white/85 transition hover:text-white"
              >
                See how it works →
              </a>
            </div>
            <dl className="mt-10 flex gap-8">
              {[
                ["~12ms", "LAN latency"],
                ["3 ways", "call · text · tap"],
                ["∞", "devices, one session"],
              ].map(([k, v]) => (
                <div key={v}>
                  <dt className="font-mono text-2xl font-semibold text-white">{k}</dt>
                  <dd className="text-xs uppercase tracking-wide text-white/45">{v}</dd>
                </div>
              ))}
            </dl>
          </div>

          {/* phone + terminal mockup */}
          <div className="relative mx-auto animate-rise [animation-delay:120ms]">
            <Terminal />
            <Phone />
          </div>
        </section>

        {/* logos / trust strip */}
        <section className="mx-auto max-w-6xl px-6 pb-8">
          <p className="text-center text-xs uppercase tracking-[0.2em] text-white/35">
            Runs the tools you already live in
          </p>
          <div className="mt-5 flex flex-wrap items-center justify-center gap-x-10 gap-y-3 font-mono text-sm text-white/40">
            {["bash", "git", "docker", "npm", "kubectl", "python", "make", "cargo"].map((t) => (
              <span key={t} className="transition hover:text-white/70">{t}</span>
            ))}
          </div>
        </section>

        {/* how it works */}
        <section id="how" className="mx-auto max-w-6xl px-6 py-20">
          <SectionHead
            kicker="How it works"
            title="Three steps to your computer in your pocket"
          />
          <div className="mt-12 grid gap-5 md:grid-cols-3">
            {steps.map((s) => (
              <div key={s.n} className="rounded-2xl glass p-6">
                <div className="font-mono text-sm text-mint">{s.n}</div>
                <h3 className="mt-3 text-lg font-semibold">{s.title}</h3>
                <p className="mt-2 text-sm leading-relaxed text-white/60">{s.body}</p>
              </div>
            ))}
          </div>
        </section>

        {/* features */}
        <section id="features" className="mx-auto max-w-6xl px-6 py-12">
          <SectionHead
            kicker="Features"
            title="Everything you need to run your machine remotely"
          />
          <div className="mt-12 grid gap-5 sm:grid-cols-2 lg:grid-cols-3">
            {features.map((f) => (
              <div
                key={f.title}
                className="group rounded-2xl glass p-6 transition hover:-translate-y-1 hover:border-mint/30"
              >
                <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-mint/10 text-mint transition group-hover:bg-mint/20">
                  <Icon name={f.icon} />
                </div>
                <h3 className="mt-4 text-lg font-semibold">{f.title}</h3>
                <p className="mt-2 text-sm leading-relaxed text-white/60">{f.body}</p>
              </div>
            ))}
          </div>
        </section>

        {/* why different */}
        <section id="different" className="mx-auto max-w-6xl px-6 py-20">
          <div className="overflow-hidden rounded-3xl glass">
            <div className="grid md:grid-cols-2">
              <div className="border-b border-white/8 p-8 md:border-b-0 md:border-r">
                <p className="text-xs uppercase tracking-[0.2em] text-white/40">
                  The old way
                </p>
                <ul className="mt-5 space-y-3 text-sm text-white/55">
                  {[
                    "SSH from a tiny keyboard, squinting at a terminal",
                    "Screen-share that lags and drains your battery",
                    "Re-auth on every device, every time",
                    "Cloud-only — useless when latency matters",
                  ].map((t) => (
                    <li key={t} className="flex gap-3">
                      <span className="mt-1 text-white/25">✕</span>
                      <span>{t}</span>
                    </li>
                  ))}
                </ul>
              </div>
              <div className="p-8">
                <p className="text-xs uppercase tracking-[0.2em] text-mint">
                  The Tether way
                </p>
                <ul className="mt-5 space-y-3 text-sm text-white/80">
                  {[
                    "Tell an AI agent what you want — it does the typing",
                    "Local network first: near-zero latency, private",
                    "Cloud relay on AWS when you leave the house",
                    "Pair once, synced across every device forever",
                  ].map((t) => (
                    <li key={t} className="flex gap-3">
                      <span className="mt-0.5 text-mint">✓</span>
                      <span>{t}</span>
                    </li>
                  ))}
                </ul>
              </div>
            </div>
          </div>
        </section>

        {/* security */}
        <section id="security" className="mx-auto max-w-6xl px-6 py-12">
          <SectionHead
            kicker="Security & control"
            title="This is the hard part. We obsess over it."
            sub="Handing an AI agent the keys to your machine is serious. So every session is boxed in, watched, logged, and killable — from anywhere, by anyone you trust."
          />
          <div className="mt-12 grid gap-5 sm:grid-cols-2 lg:grid-cols-3">
            {security.map((f) => (
              <div
                key={f.title}
                className="group rounded-2xl glass p-6 transition hover:-translate-y-1 hover:border-mint/30"
              >
                <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-violet/10 text-violet transition group-hover:bg-violet/20">
                  <Icon name={f.icon} />
                </div>
                <h3 className="mt-4 text-lg font-semibold">{f.title}</h3>
                <p className="mt-2 text-sm leading-relaxed text-white/60">{f.body}</p>
              </div>
            ))}
          </div>
        </section>

        {/* architecture */}
        <section id="arch" className="mx-auto max-w-6xl px-6 py-12">
          <SectionHead
            kicker="Architecture"
            title="Local-first, cloud-everywhere"
            sub="Tether picks the fastest path automatically — LAN when you're home, an encrypted AWS relay when you're out. Both deployed and managed with SST."
          />
          <div className="mt-12 grid items-stretch gap-4 md:grid-cols-[1fr_auto_1fr_auto_1fr]">
            <ArchNode
              label="Your devices"
              sub="phone · tablet · laptop"
              tag="call · text · tap"
            />
            <Connector label="LAN / Cloud" />
            <ArchNode
              label="Tether relay"
              sub="SST on AWS"
              tag="encrypted · serverless"
              accent
            />
            <Connector label="secure tunnel" />
            <ArchNode
              label="Your computer"
              sub="Tether agent"
              tag="runs your tools"
            />
          </div>
        </section>

        {/* CTA */}
        <section id="cta" className="mx-auto max-w-6xl px-6 py-24">
          <div className="relative overflow-hidden rounded-3xl glass px-8 py-16 text-center">
            <div className="pointer-events-none absolute inset-x-0 top-0 mx-auto h-40 w-[40rem] rounded-full bg-[radial-gradient(ellipse_at_center,rgba(56,249,200,0.25),transparent_60%)] blur-2xl" />
            <h2 className="relative text-balance text-4xl font-extrabold tracking-tight md:text-5xl">
              Your computer, <span className="text-gradient">wherever you are.</span>
            </h2>
            <p className="relative mx-auto mt-4 max-w-xl text-pretty text-white/65">
              Join the early access list and be the first to put your machine in
              your pocket — local, cloud, and synced across everything.
            </p>
            <form className="relative mx-auto mt-8 flex max-w-md flex-col gap-3 sm:flex-row">
              <input
                type="email"
                required
                placeholder="you@dev.com"
                className="w-full rounded-xl border border-white/10 bg-white/5 px-4 py-3 text-sm text-white placeholder:text-white/35 outline-none transition focus:border-mint/50"
              />
              <button
                type="submit"
                className="glow shrink-0 rounded-xl bg-mint px-5 py-3 text-sm font-semibold text-ink transition hover:brightness-110"
              >
                Get early access
              </button>
            </form>
            <p className="relative mt-3 text-xs text-white/35">
              No spam. Just a ping when the beta opens.
            </p>
          </div>
        </section>
      </main>

      {/* footer */}
      <footer className="border-t border-white/8">
        <div className="mx-auto flex max-w-6xl flex-col items-center justify-between gap-4 px-6 py-8 text-sm text-white/45 sm:flex-row">
          <div className="flex items-center gap-2.5">
            <Logo />
            <span className="font-semibold text-white/70">Tether</span>
          </div>
          <p>Control your computer from everywhere.</p>
          <p className="font-mono text-xs">© 2026 · Built on SST + AWS</p>
        </div>
      </footer>
    </div>
  );
}

function Popup() {
  const [open, setOpen] = useState(false);

  useEffect(() => {
    if (typeof window !== "undefined") {
      try {
        if (localStorage.getItem("tether_popup_dismissed")) return;
      } catch {
        /* ignore */
      }
    }
    const t = setTimeout(() => setOpen(true), 1400);
    return () => clearTimeout(t);
  }, []);

  function close() {
    setOpen(false);
    try {
      localStorage.setItem("tether_popup_dismissed", "1");
    } catch {
      /* ignore */
    }
  }

  if (!open) return null;

  return (
    <div className="fixed inset-0 z-[100] flex items-end justify-center p-4 sm:items-center">
      <button
        aria-label="Close"
        onClick={close}
        className="absolute inset-0 bg-ink/70 backdrop-blur-sm animate-rise"
      />
      <div
        role="dialog"
        aria-modal="true"
        className="relative w-full max-w-md animate-rise overflow-hidden rounded-3xl glass p-8 text-center shadow-2xl"
      >
        <div className="pointer-events-none absolute inset-x-0 top-0 mx-auto h-28 w-72 rounded-full bg-[radial-gradient(ellipse_at_center,rgba(56,249,200,0.3),transparent_60%)] blur-2xl" />
        <button
          onClick={close}
          aria-label="Close"
          className="absolute right-4 top-4 flex h-8 w-8 items-center justify-center rounded-lg text-white/45 transition hover:bg-white/5 hover:text-white"
        >
          ✕
        </button>
        <div className="relative mx-auto flex h-12 w-12 items-center justify-center rounded-2xl bg-gradient-to-br from-mint to-cyan text-ink">
          <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round">
            <circle cx="12" cy="5" r="2" />
            <circle cx="12" cy="19" r="2" />
            <path d="M12 7v10" />
          </svg>
        </div>
        <span className="relative mt-4 inline-flex items-center gap-2 rounded-full bg-mint/10 px-3 py-1 text-xs font-medium text-mint">
          <span className="h-1.5 w-1.5 rounded-full bg-mint shadow-[0_0_10px_2px_rgba(56,249,200,0.8)]" />
          Private beta now open
        </span>
        <h3 className="relative mt-4 text-2xl font-bold tracking-tight">
          Put your computer in your pocket
        </h3>
        <p className="relative mx-auto mt-2 max-w-sm text-sm leading-relaxed text-white/60">
          Tether is rolling out to a first wave of developers. Grab a spot and
          we'll hand you the keys.
        </p>
        <form
          className="relative mt-6 flex flex-col gap-3 sm:flex-row"
          onSubmit={(e) => {
            e.preventDefault();
            close();
          }}
        >
          <input
            type="email"
            required
            placeholder="you@dev.com"
            className="w-full rounded-xl border border-white/10 bg-white/5 px-4 py-3 text-sm text-white placeholder:text-white/35 outline-none transition focus:border-mint/50"
          />
          <button
            type="submit"
            className="glow shrink-0 rounded-xl bg-mint px-5 py-3 text-sm font-semibold text-ink transition hover:brightness-110"
          >
            Claim spot
          </button>
        </form>
        <button
          onClick={close}
          className="relative mt-4 text-xs text-white/40 transition hover:text-white/70"
        >
          Maybe later
        </button>
      </div>
    </div>
  );
}

function SectionHead({
  kicker,
  title,
  sub,
}: {
  kicker: string;
  title: string;
  sub?: string;
}) {
  return (
    <div className="mx-auto max-w-2xl text-center">
      <p className="text-xs font-medium uppercase tracking-[0.2em] text-mint">
        {kicker}
      </p>
      <h2 className="mt-3 text-balance text-3xl font-bold tracking-tight md:text-4xl">
        {title}
      </h2>
      {sub ? (
        <p className="mt-4 text-pretty text-white/60">{sub}</p>
      ) : null}
    </div>
  );
}

function ArchNode({
  label,
  sub,
  tag,
  accent,
}: {
  label: string;
  sub: string;
  tag: string;
  accent?: boolean;
}) {
  return (
    <div
      className={`rounded-2xl p-6 text-center ${
        accent ? "glass glow" : "glass"
      }`}
    >
      <div className={`text-base font-semibold ${accent ? "text-mint" : "text-white"}`}>
        {label}
      </div>
      <div className="mt-1 font-mono text-xs text-white/45">{sub}</div>
      <div className="mt-3 inline-block rounded-full bg-white/5 px-2.5 py-1 text-[11px] text-white/55">
        {tag}
      </div>
    </div>
  );
}

function Connector({ label }: { label: string }) {
  return (
    <div className="flex flex-col items-center justify-center gap-1 py-2 md:py-0">
      <div className="h-px w-full min-w-12 bg-gradient-to-r from-transparent via-mint/50 to-transparent md:w-12" />
      <span className="font-mono text-[10px] uppercase tracking-wide text-white/35">
        {label}
      </span>
    </div>
  );
}

function Logo() {
  return (
    <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-gradient-to-br from-mint to-cyan text-ink">
      <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round">
        <circle cx="12" cy="5" r="2" />
        <circle cx="12" cy="19" r="2" />
        <path d="M12 7v10" />
        <path d="M5 12h14" opacity="0.5" />
      </svg>
    </span>
  );
}

function Terminal() {
  return (
    <div className="rounded-2xl glass p-1.5 shadow-2xl">
      <div className="rounded-xl bg-ink-2/90 p-4 font-mono text-[12.5px] leading-relaxed">
        <div className="mb-3 flex items-center gap-1.5">
          <span className="h-2.5 w-2.5 rounded-full bg-white/15" />
          <span className="h-2.5 w-2.5 rounded-full bg-white/15" />
          <span className="h-2.5 w-2.5 rounded-full bg-white/15" />
          <span className="ml-2 text-[11px] text-white/35">tether — agent</span>
        </div>
        <p className="text-white/45"># incoming from 📱 iPhone (LAN)</p>
        <p className="text-cyan">→ "deploy the marketing site"</p>
        <p className="mt-2 text-white/70">$ sst deploy --stage prod</p>
        <p className="text-mint">✓ Marketing  https://tether.app</p>
        <p className="text-white/70">$ git push origin main</p>
        <p className="text-white/45">→ replied to phone: <span className="text-white/80">done ✅</span></p>
        <p className="mt-1 text-mint">
          $ <span className="animate-blink">▋</span>
        </p>
      </div>
    </div>
  );
}

function Phone() {
  return (
    <div className="absolute -bottom-10 -right-2 w-40 animate-float sm:-right-6 md:w-44">
      <div className="rounded-[2rem] glass p-2 shadow-2xl">
        <div className="rounded-[1.6rem] bg-ink-2 p-3">
          <div className="mx-auto mb-3 h-1 w-10 rounded-full bg-white/15" />
          <div className="flex items-center gap-2">
            <span className="flex h-7 w-7 items-center justify-center rounded-lg bg-gradient-to-br from-mint to-cyan text-[10px] font-bold text-ink">
              T
            </span>
            <span className="text-xs font-semibold">Tether</span>
            <span className="ml-auto h-1.5 w-1.5 rounded-full bg-mint shadow-[0_0_8px_2px_rgba(56,249,200,0.8)]" />
          </div>
          <div className="mt-3 space-y-2">
            <div className="ml-auto w-fit max-w-[85%] rounded-2xl rounded-br-sm bg-mint px-3 py-1.5 text-[11px] font-medium text-ink">
              deploy the marketing site
            </div>
            <div className="w-fit max-w-[85%] rounded-2xl rounded-bl-sm bg-white/8 px-3 py-1.5 text-[11px] text-white/80">
              On it — deploying to prod…
            </div>
            <div className="w-fit max-w-[85%] rounded-2xl rounded-bl-sm bg-white/8 px-3 py-1.5 text-[11px] text-white/80">
              Live ✅ tether.app
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}
