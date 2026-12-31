import assert from "node:assert/strict";
import test from "node:test";
import { digest } from "./link-real-common.mjs";
import {
  INVALID_PAIR_INPUT, INVALID_PAIR_STDIN, RECEIPT_EXECUTABLE, RECEIPT_HOME, SCENARIOS, SETUP_BRIDGE,
  boundaryVerdict, digestKey, linkRealEnvironment, overallVerdict, parseBuildInfo, sandboxVerdict, scenarioVerdicts, waylandRuntimeDir,
} from "./link-real-verdict.mjs";

const RUN = "/tmp/persona-link-real-test";
const GO = "a".repeat(64);
const pairDigest = digest(INVALID_PAIR_STDIN);
const statusOut = `${JSON.stringify({ running: false, mode: "active", paired: false })}\n`;
const reconnectErr = "persona-link is not running; start its service first\n";
const pairErr = "The pairing link has no token\n";

function spawn(args, overrides = {}) {
  return {
    executable: RECEIPT_EXECUTABLE, args, shell: false, env: { HOME: RECEIPT_HOME }, stdinBytes: 0, stdinEnded: true,
    stdinDigest: digest(""), stdout: "", stderr: "", closed: true, code: 1, signal: null, ...overrides,
  };
}
const statusSpawn = () => spawn(["status", "--json"], { stdout: statusOut });
const statusIPC = () => ({ channel: "desktop:link-status", args: [], fromSetupPage: true, mainFrame: true, settled: true, result: { running: false, paired: false, mode: "active", available: true, healthy: false } });
const commandIPC = (value, stderr) => ({ channel: "desktop:link-command", args: [value], fromSetupPage: true, mainFrame: true, settled: true, result: { ok: false, stdout: "", stderr } });
const dom = result => ({
  linkView: true, state: "Persona Link: Not running", reconnectDisabled: false, pairDisabled: false, installGuideHidden: true,
  result: result ? { text: result.trim(), className: "feedback-banner feedback-banner--error", hidden: false } : { text: "", className: "feedback-banner", hidden: true },
});

/** A sanitized Electron receipt as a successful run records it. */
function passing() {
  return {
    spawns: [
      statusSpawn(), statusSpawn(),
      spawn(["reconnect"], { stderr: reconnectErr }), statusSpawn(),
      spawn(["pair", "-"], { stderr: pairErr, stdinBytes: Buffer.byteLength(INVALID_PAIR_STDIN), stdinDigest: pairDigest }), statusSpawn(),
    ],
    ipc: [
      statusIPC(), statusIPC(),
      commandIPC({ action: "reconnect" }, reconnectErr), statusIPC(),
      commandIPC({ action: "pair-active", value: "<pairing-link>" }, pairErr), statusIPC(),
    ],
    scenarios: [
      { name: "initial-status", ipcBefore: 0, ipcAfter: 1, spawnBefore: 0, spawnAfter: 1, dom: dom() },
      { name: "status", ipcBefore: 1, ipcAfter: 2, spawnBefore: 1, spawnAfter: 2, dom: dom() },
      { name: "reconnect-without-connector", ipcBefore: 2, ipcAfter: 4, spawnBefore: 2, spawnAfter: 4, dom: dom(reconnectErr) },
      { name: "invalid-pairing-input", ipcBefore: 4, ipcAfter: 6, spawnBefore: 4, spawnAfter: 6, dom: dom(pairErr) },
    ],
  };
}

const failuresOf = (receipt, name) => scenarioVerdicts(receipt, { pairStdinDigest: pairDigest }).find(item => item.name === name).failures;

// desktop/test/link.test.ts checks that link-contract turns INVALID_PAIR_INPUT into INVALID_PAIR_STDIN.
test("the invalid pairing input carries no credential or address", () => {
  assert.doesNotMatch(INVALID_PAIR_INPUT, /token=|hub=|url=|fp=/);
  assert.doesNotMatch(INVALID_PAIR_STDIN, /token=|hub=|url=|fp=/);
});

test("the isolated environment passes nothing of the caller's environment but the display", () => {
  const saved = { ...process.env };
  Object.assign(process.env, { PERSONA_HOME: "/private", ELECTRON_DISABLE_SANDBOX: "1", ELECTRON_RUN_AS_NODE: "1", SSH_AUTH_SOCK: "/private/agent" });
  try {
    const env = linkRealEnvironment({ run: RUN, runID: "run", goDigest: GO, display: ":99", xauthority: "/tmp/auth" });
    assert.equal(env.HOME, `${RUN}/home`);
    assert.equal(env.PATH.split(":")[0], `${RUN}/bin`);
    for (const value of [env.XDG_CONFIG_HOME, env.XDG_CACHE_HOME, env.XDG_DATA_HOME, env.XDG_STATE_HOME, env.TMPDIR]) assert.ok(value.startsWith(`${RUN}/`));
    assert.equal(env.DISPLAY, ":99");
    for (const name of Object.keys(env)) assert.doesNotMatch(name, /^(?:PERSONA_(?!LINK_REAL_)|ELECTRON_|SSH_)/);
  } finally {
    for (const name of Object.keys(process.env)) if (!(name in saved)) delete process.env[name];
    Object.assign(process.env, saved);
  }
  assert.throws(() => linkRealEnvironment({ run: "relative", runID: "run", goDigest: GO }), /absolute/);
  assert.throws(() => linkRealEnvironment({ run: `${RUN}/../x`, runID: "run", goDigest: GO }), /normalized/);
  assert.throws(() => linkRealEnvironment({ run: RUN, runID: "run", goDigest: "nope" }), /Go toolchain/);
});

test("a Wayland display brings its runtime directory, and only then", () => {
  const base = { run: RUN, runID: "run", goDigest: GO };
  const wayland = linkRealEnvironment({ ...base, waylandDisplay: "wayland-0", xdgRuntimeDir: "/run/user/1000" });
  assert.equal(wayland.WAYLAND_DISPLAY, "wayland-0");
  assert.equal(wayland.XDG_RUNTIME_DIR, "/run/user/1000");
  for (const name of ["XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"]) assert.ok(wayland[name].startsWith(`${RUN}/`));
  // X only: the runtime directory stays out, even when the caller has one.
  assert.equal("XDG_RUNTIME_DIR" in linkRealEnvironment({ ...base, display: ":99", xdgRuntimeDir: "/run/user/1000" }), false);
  // An absolute socket path needs no runtime directory.
  assert.equal("XDG_RUNTIME_DIR" in linkRealEnvironment({ ...base, waylandDisplay: "/run/user/1000/wayland-0" }), false);
  for (const xdgRuntimeDir of [undefined, "", "relative", "/run/user/1000/../0", "/"]) {
    assert.throws(() => linkRealEnvironment({ ...base, waylandDisplay: "wayland-0", xdgRuntimeDir }), /XDG_RUNTIME_DIR/, String(xdgRuntimeDir));
    assert.throws(() => waylandRuntimeDir("wayland-0", xdgRuntimeDir), /xvfb-run/);
  }
});

test("a complete real-CLI receipt passes every scenario", () => {
  const verdicts = scenarioVerdicts(passing(), { pairStdinDigest: pairDigest });
  assert.deepEqual(verdicts.map(item => item.name), SCENARIOS.map(item => item.name));
  for (const verdict of verdicts) assert.deepEqual(verdict.failures, [], verdict.name);
});

test("a missing or unreached scenario fails instead of passing", () => {
  assert.ok(scenarioVerdicts(undefined).every(item => !item.ok && item.failures.includes("scenario was not reached")));
  const receipt = passing();
  receipt.scenarios[3].error = "timed out waiting for invalid-pairing-input to settle";
  assert.match(failuresOf(receipt, "invalid-pairing-input").join("\n"), /driver: timed out/);
});

test("a substituted success fails the failure scenarios", () => {
  const receipt = passing();
  receipt.spawns[2] = spawn(["reconnect"], { code: 0, stdout: "Reconnect requested.\n" });
  receipt.ipc[2].result = { ok: true, stdout: "Reconnect requested.\n", stderr: "" };
  const failures = failuresOf(receipt, "reconnect-without-connector").join("\n");
  assert.match(failures, /reported success/);
  assert.match(failures, /IPC did not return the CLI's own failure/);
});

test("a healthy or unparsable status fails", () => {
  const receipt = passing();
  receipt.spawns[1] = spawn(["status", "--json"], { code: 0, stdout: JSON.stringify({ running: true }) });
  assert.match(failuresOf(receipt, "status").join("\n"), /did not report a stopped connector|exited 0/);
  const garbled = passing();
  garbled.spawns[0].stdout = "not json";
  assert.match(failuresOf(garbled, "initial-status").join("\n"), /did not report a stopped connector/);
});

test("the executable, argv, shell and home must be production's fixed selection", () => {
  const receipt = passing();
  receipt.spawns[1].executable = "<path>";
  receipt.spawns[1].shell = true;
  receipt.spawns[1].env = { HOME: "<path>", PERSONA_HOME: "<path>" };
  const failures = failuresOf(receipt, "status").join("\n");
  assert.match(failures, /executable was <path>/);
  assert.match(failures, /through a shell/);
  assert.match(failures, /not the isolated home/);
  const argv = passing();
  argv.spawns[2].args = ["reconnect", "--force"];
  assert.match(failuresOf(argv, "reconnect-without-connector").join("\n"), /CLI processes were/);
});

test("pairing stdin must be the normalized input, and status must not get any", () => {
  const receipt = passing();
  receipt.spawns[4].stdinDigest = digest("persona://link?token=other");
  receipt.spawns[0].stdinBytes = 3;
  assert.match(failuresOf(receipt, "invalid-pairing-input").join("\n"), /not the normalized pairing input/);
  assert.match(failuresOf(receipt, "initial-status").join("\n"), /status received stdin/);
});

test("setup must show the CLI's own failure, from the setup page's main frame", () => {
  const receipt = passing();
  receipt.scenarios[2].dom.result = { text: "Something went wrong", className: "feedback-banner feedback-banner--error", hidden: false };
  receipt.ipc[4].fromSetupPage = false;
  assert.match(failuresOf(receipt, "reconnect-without-connector").join("\n"), /setup did not show the CLI's failure/);
  assert.match(failuresOf(receipt, "invalid-pairing-input").join("\n"), /not from the setup page's main frame/);
  const extra = passing();
  extra.scenarios[1].ipcAfter = 3;
  assert.match(failuresOf(extra, "status").join("\n"), /IPC calls were/);
});

test("the sandbox verdict requires the production sandbox and a confined renderer", () => {
  const good = { noSandboxSwitch: false, disableSandboxEnv: false, webPreferences: { sandbox: true, contextIsolation: true, nodeIntegration: false }, renderer: { seccomp: "2", noNewPrivs: "1" } };
  assert.deepEqual(sandboxVerdict(good), { ok: true, failures: [] });
  assert.equal(sandboxVerdict({ ...good, noSandboxSwitch: true }).ok, false);
  assert.equal(sandboxVerdict({ ...good, renderer: { seccomp: "0", noNewPrivs: "0" } }).ok, false);
  assert.equal(sandboxVerdict({ ...good, webPreferences: { ...good.webPreferences, sandbox: false } }).ok, false);
  assert.equal(sandboxVerdict(undefined).ok, false);
});

test("the boundary verdict requires exactly the production bridge and an untouched home", () => {
  const good = { setupPage: true, node: false, process: false, commands: [...SETUP_BRIDGE], otherSpawns: [], selectedExecutable: RECEIPT_EXECUTABLE, personaHome: [["bin"], ["bin", "persona-link"]] };
  assert.deepEqual(boundaryVerdict(good), { ok: true, failures: [] });
  assert.equal(boundaryVerdict({ ...good, node: true }).ok, false);
  assert.equal(boundaryVerdict({ ...good, commands: [...SETUP_BRIDGE, "runAnything"] }).ok, false);
  assert.equal(boundaryVerdict({ ...good, otherSpawns: [{ command: "xdg-open", args: [] }] }).ok, false);
  assert.equal(boundaryVerdict({ ...good, personaHome: [...good.personaHome, ["link.json"]] }).ok, false);
  assert.equal(boundaryVerdict({ ...good, selectedExecutable: "<path>" }).ok, false);
});

test("the overall verdict honours every veto", () => {
  const scenarios = scenarioVerdicts(passing(), { pairStdinDigest: pairDigest });
  const parts = {
    processReceipt: { ok: false, commandFailure: false, provenanceFailure: false },
    service: { ok: true }, sandbox: { ok: true }, boundary: { ok: true }, scenarios,
  };
  assert.deepEqual(overallVerdict(parts), { ok: true, failures: [] });
  assert.equal(overallVerdict({ ...parts, processReceipt: { commandFailure: true, provenanceFailure: false } }).ok, false);
  assert.equal(overallVerdict({ ...parts, processReceipt: { commandFailure: false, provenanceFailure: true } }).ok, false);
  assert.equal(overallVerdict({ ...parts, service: { ok: false, calls: [], expectedCalls: 4 } }).ok, false);
  assert.equal(overallVerdict({ ...parts, scenarios: scenarios.slice(1) }).ok, false);
  assert.equal(overallVerdict({ ...parts, entryError: "boom" }).ok, false);
  assert.equal(overallVerdict({}).ok, false);
});

test("build info keeps the toolchain, VCS state and package without local paths", () => {
  const info = parseBuildInfo([
    "/tmp/run/home/.persona/bin/persona-link: go1.27.1",
    "\tpath\tgithub.com/nwverse/persona/server/cmd/persona-link",
    "\tbuild\t-trimpath=true",
    "\tbuild\tGOOS=linux",
    "\tbuild\tvcs.revision=0123456789abcdef",
    "\tbuild\tvcs.modified=false",
    "\tbuild\tDEFAULT_GODEBUG=ignored",
  ].join("\n"));
  assert.equal(info.go, "go1.27.1");
  assert.deepEqual(info.package, ["github.com", "nwverse", "persona", "server", "cmd", "persona-link"]);
  assert.deepEqual(info.settings, { "-trimpath": "true", GOOS: "linux", "vcs.revision": "0123456789abcdef", "vcs.modified": "false" });
  assert.equal(digestKey("setup/setup.html"), "setup.html");
});
