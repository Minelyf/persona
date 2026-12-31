import { createRequire, syncBuiltinESMExports } from "node:module";
import { readdir, readFile } from "node:fs/promises";
import { homedir } from "node:os";
import { join, posix, resolve } from "node:path";
import { StringDecoder } from "node:string_decoder";
import { pathToFileURL } from "node:url";
import { app, BrowserWindow, ipcMain } from "electron";
import { digest, fileDigest, writeSanitizedJSON } from "./link-real-common.mjs";
import { DIST_FILES, INVALID_PAIR_INPUT, SCENARIOS, SCRIPT_FILES, SETUP_PAGE, digestKey } from "./link-real-verdict.mjs";

/**
 * Development-only Electron entry for the real-Link setup-bridge smoke (#8724); `link-real-smoke.mjs` starts it.
 *
 * It loads the unmodified production main module, which opens its own setup window with the production preload,
 * and clicks the page's own controls. Every Link call then crosses setup.js → setup-preload → setup-ipc
 * (desktop:link-status / desktop:link-command) → link.ts, which selects and runs the real `persona-link` this run built
 * into the isolated home. It is never packaged (electron-builder ships dist/ only), refuses to run packaged, without
 * its switch or outside the run's isolated environment, refuses a disabled sandbox and adds no IPC channel.
 *
 * Observed beside production code, never replacing it:
 * - `child_process.spawn` is wrapped so the receipt holds each real CLI process's argv, stdin bytes, close and output;
 *   the production call and its result are unchanged.
 * - the two Link IPC handlers are wrapped to record the sender, arguments and answer around the real handler.
 * Replaced: `app.setAsDefaultProtocolClient` / `isDefaultProtocolClient`, so a smoke never registers Persona as the
 * computer's link handler.
 */
const desktop = resolve(import.meta.dirname, "..");
const dist = join(desktop, "dist");
const run = process.env.PERSONA_LINK_REAL_RUN ?? "";
const runID = process.env.PERSONA_LINK_REAL_ID ?? "";
const goDigest = process.env.PERSONA_LINK_REAL_GO ?? "";
const home = run ? join(run, "home") : "";
const binary = home ? join(home, ".persona", "bin", "persona-link") : "";
const output = run ? join(run, "electron.json") : "";

const refusal = [
  app.isPackaged && "packaged",
  !process.argv.includes("--desktop-link-real") && "missing --desktop-link-real",
  process.platform !== "linux" && "Linux only",
  (!run || !posix.isAbsolute(run) || posix.normalize(run) !== run) && "no run root",
  !runID && "no run ID",
  !/^[a-f0-9]{64}$/.test(goDigest) && "no Go toolchain digest",
  run && homedir() !== home && "HOME is not the run's isolated home",
  process.env.PERSONA_HOME !== undefined && "PERSONA_HOME is set",
  run && (process.env.PATH ?? "").split(":")[0] !== join(run, "bin") && "PATH does not start with the service-manager double",
  app.commandLine.hasSwitch("no-sandbox") && "--no-sandbox",
  process.env.ELECTRON_DISABLE_SANDBOX !== undefined && "ELECTRON_DISABLE_SANDBOX",
].filter(Boolean);
if (refusal.length) {
  console.error(`link-real: refused (${refusal.join(", ")}); development-only, started by desktop/scripts/link-real-smoke.mjs`);
  process.exit(2);
}

const OUTPUT_LIMIT = 128 * 1024;
const spawns = [];
const otherSpawns = [];
const childProcess = createRequire(import.meta.url)("node:child_process");
const productionSpawn = childProcess.spawn;
childProcess.spawn = function observedSpawn(command, args, options) {
  const child = productionSpawn.apply(this, arguments);
  if (command !== binary) {
    otherSpawns.push({ command: String(command), args: Array.isArray(args) ? args.map(String) : [] });
    return child;
  }
  const started = Date.now();
  const record = {
    executable: command, args: Array.isArray(args) ? [...args] : [], shell: options?.shell,
    env: { HOME: options?.env?.HOME, PERSONA_HOME: options?.env?.PERSONA_HOME },
    pid: child.pid, stdinBytes: 0, stdinEnded: false, stdout: "", stderr: "", closed: false, code: null, signal: null,
    startedAt: new Date(started).toISOString(),
  };
  spawns.push(record);
  const stdin = [];
  const write = child.stdin.write;
  child.stdin.write = function observedWrite(chunk, ...rest) {
    if (chunk !== null && chunk !== undefined) stdin.push(Buffer.from(chunk));
    return write.call(this, chunk, ...rest);
  };
  const end = child.stdin.end;
  child.stdin.end = function observedEnd(chunk, ...rest) {
    if (chunk !== null && chunk !== undefined && typeof chunk !== "function") stdin.push(Buffer.from(chunk));
    record.stdinEnded = true;
    return end.call(this, chunk, ...rest);
  };
  const decoders = { stdout: new StringDecoder("utf8"), stderr: new StringDecoder("utf8") };
  const append = (name, text) => { if (record[name].length < OUTPUT_LIMIT) record[name] += text.slice(0, OUTPUT_LIMIT - record[name].length); };
  child.stdout?.on("data", chunk => append("stdout", decoders.stdout.write(chunk)));
  child.stderr?.on("data", chunk => append("stderr", decoders.stderr.write(chunk)));
  child.on("error", error => { record.error = error.message; });
  child.once("close", (code, signal) => {
    append("stdout", decoders.stdout.end());
    append("stderr", decoders.stderr.end());
    const input = Buffer.concat(stdin);
    Object.assign(record, {
      closed: true, code, signal, stdinBytes: input.length, stdinDigest: digest(input),
      endedAt: new Date().toISOString(), durationMs: Date.now() - started,
    });
  });
  return child;
};
syncBuiltinESMExports(); // link.ts's `import { spawn }` now reaches the observer

const LINK_CHANNELS = new Set(["desktop:link-status", "desktop:link-command"]);
const ipc = [];
const productionHandle = ipcMain.handle.bind(ipcMain);
ipcMain.handle = (channel, handler) => productionHandle(channel, !LINK_CHANNELS.has(channel) ? handler : async (event, ...args) => {
  const call = { channel, args: JSON.parse(JSON.stringify(args)), settled: false, startedAt: new Date().toISOString() };
  // Booleans, not the URL: the receipt sanitizer would read its `//app/…` as a local path.
  try { call.fromSetupPage = event.sender.getURL() === SETUP_PAGE; call.mainFrame = event.senderFrame === event.sender.mainFrame; } catch { call.fromSetupPage = call.mainFrame = false; }
  ipc.push(call);
  try {
    call.result = await handler(event, ...args);
    return call.result;
  } catch (error) {
    call.error = error instanceof Error ? error.message : String(error);
    throw error;
  } finally {
    call.settled = true;
    call.endedAt = new Date().toISOString();
  }
});

// A disposable smoke never registers Persona as this computer's persona:// handler.
app.setAsDefaultProtocolClient = () => true;
app.isDefaultProtocolClient = () => true;

const receipt = { schema: 1, runID, provenance: undefined, sandbox: {}, boundary: {}, scenarios: [], spawns, ipc };

/** What this Electron process runs, digested from the paths it loaded; the parent compares it with what it built. */
async function digestLoaded() {
  return {
    runID,
    binary: await fileDigest(binary),
    electron: await fileDigest(process.execPath),
    go: goDigest,
    dist: Object.fromEntries(await Promise.all(DIST_FILES.map(async name => [digestKey(name), await fileDigest(join(dist, name))]))),
    scripts: Object.fromEntries(await Promise.all(SCRIPT_FILES.map(async name => [digestKey(name), await fileDigest(join(import.meta.dirname, name))]))),
  };
}

/** Each entry as its path segments: a relative `a/b` would read as a local path to the receipt sanitizer. */
async function listTree(root, prefix = []) {
  const entries = await readdir(join(root, ...prefix), { withFileTypes: true }).catch(() => []);
  const names = [];
  for (const entry of entries.sort((a, b) => a.name.localeCompare(b.name))) {
    const name = [...prefix, entry.name];
    names.push(name);
    if (entry.isDirectory()) names.push(...await listTree(root, name));
  }
  return names;
}

async function until(label, check, timeout = 60_000) {
  const deadline = Date.now() + timeout;
  for (;;) {
    let value;
    try { value = await check(); } catch { value = undefined; }
    if (value) return value;
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${label}`);
    await new Promise(done => setTimeout(done, 50));
  }
}

const SNAPSHOT = `(() => {
  const q = selector => document.querySelector(selector);
  const shown = element => !!element && !element.hidden && element.getClientRects().length > 0;
  const banner = q('#link-result');
  const pill = q('#link-status-pill');
  return {
    linkView: shown(q('#link-settings')) && shown(q('#pair')),
    state: q('#link-state').textContent,
    pill: { text: pill.textContent, className: pill.className, hidden: pill.hidden },
    dot: q('#link-status-dot').className,
    result: { text: banner.textContent, className: banner.className, hidden: banner.hidden },
    reconnectDisabled: q('#link-reconnect').disabled,
    pairDisabled: q('#pair-submit').disabled,
    installGuideHidden: q('#link-install-guide').hidden,
  };
})()`;

const ACTIONS = {
  "#link-refresh": "document.querySelector('#link-refresh').click(); true",
  "#link-reconnect": "document.querySelector('#link-reconnect').click(); true",
  "#pair": `(() => {
    const input = document.querySelector('#pair-link');
    input.value = ${JSON.stringify(INVALID_PAIR_INPUT)};
    input.dispatchEvent(new Event('input', { bubbles: true }));
    document.querySelector('#pair').requestSubmit();
    return true;
  })()`,
};

async function drive() {
  receipt.provenance = await digestLoaded();
  await app.whenReady();
  const setup = await until("the production setup window", () => BrowserWindow.getAllWindows()
    .find(window => !window.isDestroyed() && window.webContents.getURL() === SETUP_PAGE && !window.webContents.isLoading()));
  const page = code => setup.webContents.executeJavaScript(code, true);

  const prefs = setup.webContents.getLastWebPreferences() ?? {};
  const rendererStatus = await readFile(`/proc/${setup.webContents.getOSProcessId()}/status`, "utf8").catch(() => "");
  const field = name => rendererStatus.match(new RegExp(`^${name}:\\s*(.*)$`, "m"))?.[1]?.trim();
  receipt.sandbox = {
    noSandboxSwitch: app.commandLine.hasSwitch("no-sandbox"),
    disableSandboxEnv: process.env.ELECTRON_DISABLE_SANDBOX !== undefined,
    webPreferences: { sandbox: prefs.sandbox, contextIsolation: prefs.contextIsolation, nodeIntegration: prefs.nodeIntegration },
    renderer: { seccomp: field("Seccomp"), noNewPrivs: field("NoNewPrivs"), pidNamespaces: field("NSpid")?.split(/\s+/).length },
  };
  const { personaLinkExecutable } = await import(pathToFileURL(join(dist, "link.js")).href);
  receipt.boundary = {
    setupPage: setup.webContents.getURL() === SETUP_PAGE,
    ...await page("({ node: typeof require !== 'undefined', process: typeof process !== 'undefined', commands: Object.keys(window.desktopSetup).sort() })"),
    selectedExecutable: personaLinkExecutable(),
  };

  let lastSnapshot = "";
  const settled = async target => {
    if (ipc.length < target || ipc.some(call => !call.settled) || spawns.some(item => !item.closed)) return false;
    // The renderer applies the answer after it arrives: the page must look the same on two polls in a row.
    const snapshot = JSON.stringify(await page(SNAPSHOT));
    const stable = snapshot === lastSnapshot;
    lastSnapshot = snapshot;
    return stable ? JSON.parse(snapshot) : false;
  };

  for (const expected of SCENARIOS) {
    const startup = expected.control === "startup";
    const step = { name: expected.name, control: expected.control, ipcBefore: startup ? 0 : ipc.length, spawnBefore: startup ? 0 : spawns.length };
    receipt.scenarios.push(step);
    try {
      const target = step.ipcBefore + expected.ipc.length;
      lastSnapshot = "";
      if (startup) {
        await until("the first status", () => ipc.length >= target && ipc.every(call => call.settled));
        // Onboarding opens on the hub form; Link lives behind its own button, as a person reaches it.
        await page("document.querySelector('#open-link-view').click(); true");
      } else {
        await page(ACTIONS[expected.control]);
      }
      step.dom = await until(`${expected.name} to settle`, () => settled(target));
    } catch (error) {
      step.error = error instanceof Error ? error.message : String(error);
      step.dom = await page(SNAPSHOT).catch(() => undefined);
    } finally {
      step.ipcAfter = ipc.length;
      step.spawnAfter = spawns.length;
    }
    if (step.error) break;
  }
  receipt.boundary.otherSpawns = otherSpawns;
  receipt.boundary.personaHome = await listTree(join(home, ".persona"));
}

const deadline = setTimeout(() => { void finish(new Error("the smoke did not finish within 150 seconds")); }, 150_000);
let finishing = false;
async function finish(error) {
  if (finishing) return;
  finishing = true;
  clearTimeout(deadline);
  if (error) receipt.error = error instanceof Error ? error.message : String(error);
  try {
    await writeSanitizedJSON(output, receipt, run, [desktop]);
  } catch (cause) {
    console.error(`link-real: the receipt could not be written: ${cause instanceof Error ? cause.message : cause}`);
    app.exit(1);
    return;
  }
  if (error) { app.exit(1); return; }
  // A normal quit through the production handlers; a hang there is a failed command, not a pass.
  setTimeout(() => app.exit(4), 15_000).unref();
  app.quit();
}

// The production entry loads before anything slow: it registers its schemes as privileged as it is evaluated, which
// Electron accepts only before ready.
await import(pathToFileURL(join(dist, "main.js")).href);
drive().then(() => finish(), finish);
