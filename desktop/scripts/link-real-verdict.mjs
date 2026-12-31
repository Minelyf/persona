import { posix } from "node:path";
import { PAIR_INPUT } from "./link-real-common.mjs";

/**
 * The pure half of the real-Link setup-bridge smoke (#8724): the isolated environment, the artifacts whose digests form
 * the provenance, and the verdict over a sanitized receipt. Nothing here starts a process or reads the computer.
 */

/** A syntactically accepted link pairing URI without a token: setup forwards it to the real CLI, which must refuse it
 *  before any network access. It is a fixed test value, not a credential. */
export const INVALID_PAIR_INPUT = `${PAIR_INPUT}persona_link_real=missing-token`;
/** What desktop/src/link-contract.cts hands the CLI on stdin for INVALID_PAIR_INPUT. */
export const INVALID_PAIR_STDIN = "persona://link?persona_link_real=missing-token";

/** The sanitized receipt names the run root `<run>`, so these are the paths the production selection must reach. */
export const RECEIPT_HOME = "<run>/home";
export const RECEIPT_EXECUTABLE = "<run>/home/.persona/bin/persona-link";
export const SETUP_PAGE = "persona-setup://app/setup.html";

/** The production files on the path under test, relative to desktop/dist. Receipts key each digest by its file name:
 *  the sanitizer would read a slash in a key as the start of a path. */
export const DIST_FILES = Object.freeze([
  "main.js", "setup-ipc.js", "setup-page.js", "link.js", "link-contract.cjs", "setup-preload.cjs", "setup/setup.html", "setup/setup.cjs",
  "setup/setup-connections.cjs",
]);
export const digestKey = name => posix.basename(name);
/** The development files of this smoke, relative to desktop/scripts. */
export const SCRIPT_FILES = Object.freeze([
  "link-real-smoke.mjs", "link-real-main.mjs", "link-real-common.mjs", "link-real-verdict.mjs",
]);
/** The setup bridge methods the production preload exposes; the smoke must see exactly these. */
export const SETUP_BRIDGE = Object.freeze([
  "editConnection", "getConnection", "getHub", "getLaunchAtLogin", "linkCommand", "linkStatus", "onConnectionChange",
  "onPairingLink", "openExternal", "saveHub", "setLaunchAtLogin", "setShortcut", "takePairingLink", "testConnection",
]);

/**
 * The scenarios in the order the Electron entry drives them. `ipc` and `spawns` are the Link IPC calls and real CLI
 * processes each step must add: every command refreshes the status afterwards, so each costs a second status call.
 */
export const SCENARIOS = Object.freeze([
  { name: "initial-status", control: "startup", ipc: ["desktop:link-status"], spawns: [["status", "--json"]] },
  { name: "status", control: "#link-refresh", ipc: ["desktop:link-status"], spawns: [["status", "--json"]] },
  { name: "reconnect-without-connector", control: "#link-reconnect", ipc: ["desktop:link-command", "desktop:link-status"], spawns: [["reconnect"], ["status", "--json"]] },
  { name: "invalid-pairing-input", control: "#pair", ipc: ["desktop:link-command", "desktop:link-status"], spawns: [["pair", "-"], ["status", "--json"]] },
]);

/**
 * A fresh environment for Electron and, through link.ts, the real CLI. Nothing of the caller's environment passes
 * except the display the caller chose; PERSONA_* and ELECTRON_* never pass, and PATH puts the systemctl double first.
 * With a Wayland display, the runtime directory passes too: libwayland resolves a relative socket name against it.
 * It passes only beside WAYLAND_DISPLAY and only as a normalized absolute path; the other XDG directories stay in the run.
 */
export function linkRealEnvironment({ run, runID, goDigest, display, xauthority, waylandDisplay, xdgRuntimeDir } = {}) {
  if (typeof run !== "string" || !posix.isAbsolute(run) || posix.normalize(run) !== run) throw new Error("the run root must be a normalized absolute path");
  if (typeof runID !== "string" || !runID) throw new Error("a run ID is required");
  if (typeof goDigest !== "string" || !/^[a-f0-9]{64}$/.test(goDigest)) throw new Error("the Go toolchain digest is required");
  const runtime = waylandDisplay ? waylandRuntimeDir(waylandDisplay, xdgRuntimeDir) : undefined;
  const home = posix.join(run, "home");
  return {
    HOME: home,
    PATH: `${posix.join(run, "bin")}:/usr/bin:/bin`,
    LANG: "C.UTF-8",
    LC_ALL: "C.UTF-8",
    XDG_CONFIG_HOME: posix.join(home, ".config"),
    XDG_CACHE_HOME: posix.join(home, ".cache"),
    XDG_DATA_HOME: posix.join(home, ".local", "share"),
    XDG_STATE_HOME: posix.join(home, ".local", "state"),
    TMPDIR: posix.join(run, "tmp"),
    PERSONA_LINK_REAL_RUN: run,
    PERSONA_LINK_REAL_ID: runID,
    PERSONA_LINK_REAL_GO: goDigest,
    ...(display ? { DISPLAY: display } : {}),
    ...(xauthority ? { XAUTHORITY: xauthority } : {}),
    ...(waylandDisplay ? { WAYLAND_DISPLAY: waylandDisplay } : {}),
    ...(runtime ? { XDG_RUNTIME_DIR: runtime } : {}),
  };
}

/** The runtime directory a Wayland display needs: none for an absolute socket path, else a normalized absolute one. */
export function waylandRuntimeDir(waylandDisplay, xdgRuntimeDir) {
  if (posix.isAbsolute(waylandDisplay)) return undefined;
  if (typeof xdgRuntimeDir !== "string" || !posix.isAbsolute(xdgRuntimeDir) || posix.normalize(xdgRuntimeDir) !== xdgRuntimeDir || xdgRuntimeDir === "/") {
    throw new Error("WAYLAND_DISPLAY names a socket relative to XDG_RUNTIME_DIR, which is unset or not a normalized absolute path; set it or use an X display (xvfb-run -a)");
  }
  return xdgRuntimeDir;
}

/** The build settings `go version -m` reports: toolchain, VCS revision and whether the tree was modified. */
export function parseBuildInfo(text) {
  const lines = String(text ?? "").split("\n");
  const info = { go: /:\s*(go\S+)\s*$/.exec(lines[0] ?? "")?.[1], settings: {} };
  for (const line of lines.slice(1)) {
    const [kind, value] = line.trim().split("\t");
    if (kind === "path") info.package = value?.split("/"); // segments: the receipt sanitizer reads "/…" as a local path
    if (kind === "build" && value?.includes("=")) {
      const [key, ...rest] = value.split("=");
      if (["-trimpath", "CGO_ENABLED", "GOOS", "GOARCH", "vcs", "vcs.revision", "vcs.time", "vcs.modified"].includes(key)) info.settings[key] = rest.join("=");
    }
  }
  return info;
}

const same = (a, b) => JSON.stringify(a) === JSON.stringify(b);
const lastLine = text => String(text ?? "").trim();

function parseJSON(text) {
  try { return JSON.parse(text); } catch { return undefined; }
}

/** One real CLI process: the fixed executable and argv, no shell, the isolated home and a genuine close. */
function spawnFailures(spawn, args, label) {
  const failures = [];
  if (!spawn) return [`${label}: no real persona-link process was observed`];
  if (spawn.executable !== RECEIPT_EXECUTABLE) failures.push(`${label}: executable was ${spawn.executable}`);
  if (!same(spawn.args, args)) failures.push(`${label}: argv was ${JSON.stringify(spawn.args)}`);
  if (spawn.shell !== false) failures.push(`${label}: spawned through a shell`);
  if (spawn.env?.HOME !== RECEIPT_HOME || spawn.env?.PERSONA_HOME !== undefined) failures.push(`${label}: not the isolated home`);
  if (spawn.closed !== true || spawn.error) failures.push(`${label}: no genuine close (${spawn.error ?? "still open"})`);
  if (!Number.isInteger(spawn.code) || spawn.signal !== null) failures.push(`${label}: exit ${spawn.code} signal ${spawn.signal}`);
  if (spawn.stdinEnded !== true) failures.push(`${label}: stdin was not closed`);
  return failures;
}

function statusFailures(spawn, ipc, label) {
  const failures = [...spawnFailures(spawn, ["status", "--json"], label)];
  if (!spawn) return failures;
  if (spawn.stdinBytes !== 0) failures.push(`${label}: status received stdin`);
  const report = parseJSON(spawn.stdout);
  // A new home has no connector: the real CLI reports it as not running and exits 1, never a substituted success.
  if (!report || report.running !== false) failures.push(`${label}: status --json did not report a stopped connector`);
  if (spawn.code !== 1) failures.push(`${label}: status exited ${spawn.code}, expected 1 for a stopped connector`);
  if (ipc?.channel !== "desktop:link-status") failures.push(`${label}: no desktop:link-status call`);
  else if (ipc.result?.available !== true || ipc.result?.healthy !== false || ipc.result?.running !== false) {
    failures.push(`${label}: IPC answered ${JSON.stringify(ipc.result)}`);
  }
  return failures;
}

function commandFailures(spawn, ipc, dom, { label, args, linkAction, stdinBytes, stdinDigest, stderr }) {
  const failures = [...spawnFailures(spawn, args, label)];
  if (ipc?.channel !== "desktop:link-command" || ipc.args?.[0]?.action !== linkAction) failures.push(`${label}: no desktop:link-command ${linkAction} call`);
  if (!spawn) return failures;
  if (spawn.stdinBytes !== stdinBytes) failures.push(`${label}: stdin carried ${spawn.stdinBytes} bytes, expected ${stdinBytes}`);
  if (stdinDigest && spawn.stdinDigest !== stdinDigest) failures.push(`${label}: stdin was not the normalized pairing input`);
  if (spawn.code === 0) failures.push(`${label}: the real CLI reported success`);
  if (!stderr.test(spawn.stderr ?? "")) failures.push(`${label}: stderr was ${JSON.stringify(spawn.stderr)}`);
  if (ipc?.result?.ok !== false || ipc.result.stderr !== spawn.stderr) failures.push(`${label}: IPC did not return the CLI's own failure`);
  if (dom?.result?.hidden !== false || !String(dom.result.className).includes("feedback-banner--error") || dom.result.text !== lastLine(spawn.stderr)) {
    failures.push(`${label}: setup did not show the CLI's failure (${JSON.stringify(dom?.result)})`);
  }
  return failures;
}

/** Per-scenario verdicts over the sanitized Electron receipt. A missing observation is a failure, never a pass. */
export function scenarioVerdicts(receipt, { pairStdinDigest } = {}) {
  const ipcAll = Array.isArray(receipt?.ipc) ? receipt.ipc : [];
  const spawnAll = Array.isArray(receipt?.spawns) ? receipt.spawns : [];
  const steps = Array.isArray(receipt?.scenarios) ? receipt.scenarios : [];
  return SCENARIOS.map(expected => {
    const step = steps.find(item => item?.name === expected.name);
    if (!step) return { name: expected.name, ok: false, failures: ["scenario was not reached"] };
    const ipc = ipcAll.slice(step.ipcBefore, step.ipcAfter);
    const spawns = spawnAll.slice(step.spawnBefore, step.spawnAfter);
    const failures = [];
    if (step.error) failures.push(`driver: ${step.error}`);
    if (!same(ipc.map(item => item?.channel), expected.ipc)) failures.push(`IPC calls were ${JSON.stringify(ipc.map(item => item?.channel))}`);
    if (!same(spawns.map(item => item?.args), expected.spawns)) failures.push(`CLI processes were ${JSON.stringify(spawns.map(item => item?.args))}`);
    for (const call of ipc) {
      if (call?.fromSetupPage !== true || call.mainFrame !== true) failures.push(`${call?.channel}: not from the setup page's main frame`);
      if (call?.error) failures.push(`${call.channel}: handler threw ${call.error}`);
    }
    const dom = step.dom;
    if (!dom?.linkView) failures.push("the Link view was not shown");
    switch (expected.name) {
      case "initial-status":
      case "status":
        failures.push(...statusFailures(spawns[0], ipc[0], expected.name));
        if (dom?.reconnectDisabled !== false || dom?.installGuideHidden !== true) failures.push(`setup did not show an installed, stopped Link (${JSON.stringify(dom)})`);
        break;
      case "reconnect-without-connector":
        failures.push(...commandFailures(spawns[0], ipc[0], dom, { label: "reconnect", args: ["reconnect"], linkAction: "reconnect", stdinBytes: 0, stderr: /not running/i }));
        failures.push(...statusFailures(spawns[1], ipc[1], "reconnect refresh"));
        break;
      case "invalid-pairing-input":
        if (ipc[0]?.args?.[0]?.value !== "<pairing-link>") failures.push("pairing: the renderer did not send the pairing input");
        failures.push(...commandFailures(spawns[0], ipc[0], dom, {
          label: "pairing", args: ["pair", "-"], linkAction: "pair-active", stdinBytes: Buffer.byteLength(INVALID_PAIR_STDIN), stdinDigest: pairStdinDigest, stderr: /no token/i,
        }));
        failures.push(...statusFailures(spawns[1], ipc[1], "pairing refresh"));
        break;
    }
    return { name: expected.name, ok: failures.length === 0, failures };
  });
}

/** The production sandbox stays on: no switch or variable disables it, and the setup renderer is confined. */
export function sandboxVerdict(sandbox) {
  const failures = [];
  if (sandbox?.noSandboxSwitch !== false) failures.push("--no-sandbox was present");
  if (sandbox?.disableSandboxEnv !== false) failures.push("ELECTRON_DISABLE_SANDBOX was set");
  const prefs = sandbox?.webPreferences;
  if (prefs?.sandbox !== true || prefs?.contextIsolation !== true || prefs?.nodeIntegration !== false) failures.push(`setup webPreferences were ${JSON.stringify(prefs)}`);
  if (sandbox?.renderer?.seccomp !== "2" || sandbox?.renderer?.noNewPrivs !== "1") failures.push(`setup renderer confinement was ${JSON.stringify(sandbox?.renderer)}`);
  return { ok: failures.length === 0, failures };
}

/** The page keeps exactly the production preload: no Node and only the setup bridge's own methods. */
export function boundaryVerdict(boundary) {
  const failures = [];
  if (boundary?.setupPage !== true) failures.push("the window driven was not the production setup page");
  if (boundary?.node !== false || boundary?.process !== false) failures.push("the setup page could reach Node");
  if (!same(boundary?.commands, SETUP_BRIDGE)) failures.push(`setup bridge was ${JSON.stringify(boundary?.commands)}`);
  if (Array.isArray(boundary?.otherSpawns) && boundary.otherSpawns.length > 0) failures.push(`other processes were spawned: ${JSON.stringify(boundary.otherSpawns)}`);
  if (boundary?.selectedExecutable !== RECEIPT_EXECUTABLE) failures.push(`production selection chose ${boundary?.selectedExecutable}`);
  // A failed local refusal writes nothing: the isolated home holds only the binary this run built.
  if (!same(boundary?.personaHome, [["bin"], ["bin", "persona-link"]])) failures.push(`the isolated Persona home holds ${JSON.stringify(boundary?.personaHome)}`);
  return { ok: failures.length === 0, failures };
}

/**
 * The development receipt's verdict. `processReceipt` is link-real-common's receiptVerdict, which never authorizes removing
 * the run root; it contributes only its command and provenance vetoes.
 */
export function overallVerdict({ processReceipt, service, scenarios = [], sandbox, boundary, entryError }) {
  const failures = [];
  if (entryError) failures.push(`Electron entry: ${entryError}`);
  if (processReceipt?.commandFailure !== false) failures.push("a captured command (Go build or Electron) did not close cleanly with exit 0 and an empty process group");
  if (processReceipt?.provenanceFailure !== false) failures.push("Electron did not load the artifacts this run built and digested");
  if (service?.ok !== true) failures.push(`service manager: ${JSON.stringify({ calls: service?.calls, expected: service?.expectedCalls })}`);
  if (sandbox?.ok !== true) failures.push(...(sandbox?.failures ?? ["sandbox evidence missing"]));
  if (boundary?.ok !== true) failures.push(...(boundary?.failures ?? ["boundary evidence missing"]));
  if (scenarios.length !== SCENARIOS.length) failures.push("not every scenario was judged");
  for (const scenario of scenarios) for (const failure of scenario.failures) failures.push(`${scenario.name}: ${failure}`);
  return { ok: failures.length === 0, failures };
}
