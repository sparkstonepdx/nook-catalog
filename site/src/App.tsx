import { For, Show, createSignal, onCleanup, onSettled } from "solid-js";
import { apps, appPath, generated, imageURL, installLink, official, provided, providers, repo, users, type App as CatalogApp } from "./catalog";

const NOOK = "https://nook.sparkstonepdx.com";
const KEY = "nook-dashboard";

// One component for every page, picked by path: the prerender renders each path, and the client hydrates
// the same one.
export default function App(props: { path: string }) {
  const app = () => apps.find((a) => props.path === appPath(a.id));
  return (
    <>
      <header class="navbar navbar-flush top-bar">
        <a href="/" class="brand">
          <svg class="brand-mark" viewBox="0 0 64 64" aria-hidden="true"><path d="M12 60V30a20 20 0 0 1 40 0v30Z M19 32a5 5 0 0 1 5-5h16a5 5 0 0 1 5 5v16a5 5 0 0 1-5 5H24a5 5 0 0 1-5-5Z" fill="currentColor" fill-rule="evenodd" /><rect x="25.5" y="33.5" width="13" height="13" rx="3" fill="#e0a43a" /></svg>
          nook <span class="brand-sub">apps</span>
        </a>
        <nav class="top-links" aria-label="nook">
          <a class="btn btn-ghost btn-sm" href={NOOK}>What's nook?</a>
          <a class="btn btn-ghost btn-sm" href={`${NOOK}/docs/`}>Docs</a>
        </nav>
      </header>
      <main class="container page">
        <Show when={props.path === "/"} fallback={<Show when={app()} fallback={<NotFound />}>{(a) => <AppPage app={a()} />}</Show>}>
          <Home />
        </Show>
      </main>
      <footer class="site-footer">
        <span>{official ? "The official nook catalog." : `A community catalog, ${repo}.`} Your server checks that nothing has been changed before it installs an app.</span>
        <a class="link" href={`https://github.com/${repo}`}>Source</a>
      </footer>
    </>
  );
}

function Home() {
  return (
    <>
      <section class="hero">
        <h1>Apps you own, on your own server</h1>
        <p class="lede">Install analytics, notifications, file sharing, databases and more on your nook server. Each app is kept apart from the others. Apps can update by themselves, and if an update fails, most go back to the version that worked.</p>
        <Show when={official} fallback={<p class="hint">This is a community catalog, {repo}. nook asks if you trust it before you install anything from it.</p>}>
          <p class="trust"><span class="badge badge-success verified"><span aria-hidden="true">✓</span> Verified</span> We make or check every app here. Your server refuses a download that has been changed since.</p>
        </Show>
      </section>
      <ul class="shelf" aria-label="Apps">
        <For each={apps}>
          {(a) => (
            <li><a class="shelf-card" href={appPath(a.id)}>
              <AppIcon app={a} />
              <span class="shelf-text"><span class="shelf-name">{a.name}</span><span class="shelf-blurb">{summary(a.description)}</span></span>
            </a></li>
          )}
        </For>
      </ul>
      <section class="no-nook">
        <h2>No nook yet?</h2>
        <p>nook runs your sites and apps on a Debian server of your own. <a class="link" href={NOOK}>See what it does</a> or <a class="link" href={`${NOOK}/docs/#install`}>install it</a>.</p>
      </section>
      <p class="hint">{apps.length} {apps.length === 1 ? "app" : "apps"}. Last updated {new Date(generated).toISOString().slice(0, 10)}.</p>
    </>
  );
}

// The short line a card shows: the description up to its first colon or full stop.
function summary(d: string) {
  const m = d.match(/^[^:.]{12,}?[:.](\s|$)/);
  return m ? m[0].replace(/[:.]\s*$/, "") : d;
}

// An app without an icon gets its initial on a coin of its own colour, picked from its id.
function coinHue(id: string) {
  let h = 0;
  for (const c of id) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  return Math.round((h * 137.508) % 360); // golden angle: neighbours land far apart on the wheel
}

function AppIcon(props: { app: CatalogApp; big?: boolean }) {
  return (
    <Show when={props.app.icon} fallback={<span class={["app-coin", { big: props.big }]} style={{ "--hue": coinHue(props.app.id) }} aria-hidden="true">{props.app.name.slice(0, 1).toUpperCase()}</span>}>
      {(i) => <img class={["app-coin", { big: props.big }]} src={imageURL(i())} alt="" width={props.big ? 64 : 44} height={props.big ? 64 : 44} />}
    </Show>
  );
}

function Experimental() {
  return <span class="badge badge-warning experimental" title="New, or not tested much yet">Experimental</span>;
}

function Verified() {
  return <Show when={official}><span class="badge badge-success verified" title="In the official nook catalog"><span aria-hidden="true">✓</span> Verified</span></Show>;
}

function AppPage(props: { app: CatalogApp }) {
  const [open, setOpen] = createSignal(false);
  const a = () => props.app;
  const arches = () => Object.keys(a().artifacts ?? {}).join(", ");
  return (
    <>
      <div class="back-row"><a class="btn btn-ghost btn-sm back" href="/">‹ All apps</a></div>
      <section class="app-head">
        <AppIcon app={a()} big />
        <div class="app-title">
          <h1>{a().name}</h1>
          <p class="cmd-line"><Verified /> <Show when={a().experimental}><Experimental /></Show> <span class="mono text-secondary">{a().version}</span></p>
        </div>
      </section>
      <p class="lede">{a().description}</p>
      <div class="install-row">
        <button class="btn btn-lg" onClick={() => setOpen(true)}>Install on nook</button>
      </div>

      <Show when={a().screenshots?.length}>
        <ul class="gallery" aria-label="Screenshots">
          <For each={a().screenshots}>
            {(i) => <li><a href={imageURL(i)}><img src={imageURL(i)} alt={i.alt ?? ""} width={i.width} height={i.height} style={i.width && i.height ? { "--ar": `${i.width} / ${i.height}` } : undefined} loading="lazy" /></a></li>}
          </For>
        </ul>
      </Show>

      <section class="section">
        <h2>Details</h2>
        <dl class="facts card">
          <dt>Kind</dt><dd>{{ web: "A website with its own address", service: "Runs in the background", cron: "Runs on a schedule", runtime: "Runs your other apps, like a programming language" }[a().kind || "web"]}</dd>
          <Show when={a().license}><dt>License</dt><dd>{a().license}</dd></Show>
          <Show when={a().memory}><dt>Memory</dt><dd>Up to {a().memory}</dd></Show>
          <Show when={arches()}><dt>Processors</dt><dd>{arches()}</dd></Show>
          <Show when={a().nook}><dt>Needs</dt><dd>nook {a().nook} or newer</dd></Show>
          <Show when={a().ports?.length}><dt>Public ports</dt><dd>{a().ports!.join(", ")}</dd></Show>
        </dl>
      </section>

      <Show when={provided(a()).length}>
        <section class="section">
          <h2>What your other apps can use</h2>
          <p class="hint">Once it's installed, you can connect your other apps and sites to these.</p>
          <ul class="list">
            <For each={provided(a())}>{(p) => <li class="row"><span class="row-main"><span class="mono">{p.name}</span><Show when={p.desc}><small>{p.desc}</small></Show><Show when={users(p.name).length}><small>Used by <For each={users(p.name)}>{(u, i) => <>{i() ? ", " : ""}<a class="link" href={appPath(u.id)}>{u.name}</a></>}</For></small></Show></span></li>}</For>
          </ul>
        </section>
      </Show>

      <Show when={a().needs?.length}>
        <section class="section">
          <h2>Works with</h2>
          <ul class="list">
            <For each={a().needs}>
              {(n) => (
                <li class="row"><span class="row-main"><span class="mono">{n.replace(/[?<>=~^].*$/, "")}</span><small>
                  {n.endsWith("?") ? "Optional. " : "Required. "}
                  <Show when={providers(n).length} fallback="No app in this catalog provides it yet.">
                    From <For each={providers(n)}>{(p, i) => <>{i() ? ", " : ""}<a class="link" href={appPath(p.id)}>{p.name}</a></>}</For>
                  </Show>
                </small></span></li>
              )}
            </For>
          </ul>
        </section>
      </Show>

      <Show when={a().env?.length}>
        <section class="section">
          <h2>Settings</h2>
          <ul class="list">
            <For each={a().env}>
              {(f) => <li class="row"><span class="row-main"><span class="mono">{f.key}</span><small>{f.desc}<Show when={f.default}>. If you leave it, nook uses <span class="mono">{f.default}</span></Show></small></span></li>}
            </For>
          </ul>
        </section>
      </Show>

      <Show when={a().homepage || a().repo}>
        <section class="section">
          <h2>About the project</h2>
          <ul class="list">
            <Show when={a().homepage}><li><a class="row" href={a().homepage}><span class="row-main"><span>Homepage</span><small class="mono">{a().homepage!.replace(/^https:\/\//, "")}</small></span><span class="row-end"><span class="chev">↗</span></span></a></li></Show>
            <Show when={a().repo}><li><a class="row" href={a().repo}><span class="row-main"><span>Source code</span><small class="mono">{a().repo!.replace(/^https:\/\//, "")}</small></span><span class="row-end"><span class="chev">↗</span></span></a></li></Show>
          </ul>
        </section>
      </Show>

      <Show when={open()}><InstallSheet app={a()} onClose={() => setOpen(false)} /></Show>
    </>
  );
}

// Asks once for your dashboard's address, then opens the install sheet there. The address stays in this
// browser only.
function InstallSheet(props: { app: CatalogApp; onClose: () => void }) {
  const [host, setHost] = createSignal("");
  const [copied, setCopied] = createSignal(false);
  const opened = performance.now();
  let input!: HTMLInputElement;
  onSettled(() => {
    try { setHost(localStorage.getItem(KEY) || ""); } catch { /* storage off */ }
    const key = (e: KeyboardEvent) => e.key === "Escape" && props.onClose();
    document.addEventListener("keydown", key);
    document.body.style.overflow = "hidden";
    input?.focus();
    onCleanup(() => { document.removeEventListener("keydown", key); document.body.style.overflow = ""; });
  });
  const cli = () => official
    ? `nook-admin store install ${props.app.id}`
    : `nook-admin store catalogs add ${repo}\nnook-admin store install ${props.app.id} --catalog ${repo.toLowerCase().replace("/", "-")}`;
  const go = (e: SubmitEvent) => {
    e.preventDefault();
    const h = host().trim();
    if (!h) return;
    try { localStorage.setItem(KEY, h); } catch { /* storage off */ }
    location.href = installLink(h, props.app.id);
  };
  return (
    <div class="sheet-backdrop" onClick={(e) => e.target === e.currentTarget && performance.now() - opened > 400 && props.onClose()}>
      <div class="sheet" role="dialog" aria-modal="true" aria-label={`Install ${props.app.name}`}>
        <div class="sheet-grip" />
        <div class="sheet-header">
          <h2>Install {props.app.name}</h2>
          <button class="icon-btn" aria-label="Close" onClick={() => props.onClose()}>×</button>
        </div>
        <div class="sheet-body">
          <form id="install" class="stack" onSubmit={go}>
            <label class="label">Your nook dashboard
              <input ref={input} class="input mono" name="host" value={host()} onInput={(e) => setHost(e.currentTarget.value)} placeholder="admin.example.com" inputmode="url" autocomplete="url" autocapitalize="off" spellcheck={false} required />
              <small class="hint">Your dashboard opens, and you choose the app's name and address there. Only this browser remembers what you type here.</small>
            </label>
            <Show when={!official}><div class="alert alert-warning"><span>This app is from a community catalog. nook asks if you trust it first.</span></div></Show>
          </form>
          <details class="cli">
            <summary>Use a command instead</summary>
            <p class="hint">Run this on your server, as root.</p>
            <pre class="output">{cli()}</pre>
            <button class="btn btn-secondary btn-sm" onClick={() => { navigator.clipboard?.writeText(cli()); setCopied(true); }}>{copied() ? "Copied" : "Copy"}</button>
          </details>
          <p class="hint">No nook yet? <a class="link" href={NOOK}>Set one up</a> on a Debian server.</p>
        </div>
        <div class="sheet-footer">
          <button class="btn btn-secondary" onClick={() => props.onClose()}>Cancel</button>
          <button class="btn" type="submit" form="install">Open my dashboard</button>
        </div>
      </div>
    </div>
  );
}

function NotFound() {
  return <><h1>Page not found</h1><p class="lede">There's no app at this address. It may have been removed. <a class="link" href="/">See all apps</a></p></>;
}
