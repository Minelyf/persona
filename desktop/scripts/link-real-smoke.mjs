import { randomUUID } from "node:crypto";
import { mkdir, mkdtemp, readFile, realpath, writeFile } from "node:fs/promises";
import { homedir, tmpdir } from "node:os";
import { delimiter, join, resolve } from "node:path";
import electron from "electron";
import {
  assertSensitiveTextAbsent, atomicWriteJSON, digest, exists, fileDigest, readServiceCalls, receiptVerdict, runCaptured, sanitize,
  sanitizeJSON, serviceVerdict, writeFailureReceipt, writeSystemctlDouble,
} from "./link-real-common.mjs";
import {
  DIST_FILES, INVALID_PAIR_STDIN, SCRIPT_FILES, boundaryVerdict, digestKey, linkRealEnvironment, overallVerdict, parseBuildInfo, sandboxVerdict,
  scenarioVerdicts, waylandRuntimeDir,
} from "./link-real-verdict.mjs";

/**
 * Opt-in local verification of the real Persona Link CLI through the production Electron setup bridge (#8724).
 *
 *   npm --prefix desktop run test:link-real            (on a headless Linux computer: xvfb-run -a npm --prefix desktop run …)
 *
 * It builds `persona-link` from this checkout's `server/cmd/persona-link` into a new temporary home's fixed
 * `.persona/bin`, then starts the unmodified production main module through `link-real-main.mjs` with the normal
 * Chromium sandbox. The setup window's own controls drive three real CLI paths: `status --json`, `reconnect` with no
 * connector running, and a pairing link without a token, which the CLI refuses before any network access. Each Link
 * call crosses setup.js → setup-preload → setup-ipc → link.ts → the real executable.
 *
 * Isolation: Electron and the CLI get a fresh environment (linkRealEnvironment) whose HOME, XDG directories and Electron
 * profile live in the run root, and whose PATH starts with link-real-common's systemctl double, so `status` cannot read
 * or change this computer's user services. Nothing is installed, paired or started, and no hub is contacted.
 *
 * The run root keeps receipt.json (the verdict and every sanitized observation), electron.json (the Electron entry's
 * sanitized record), electron.log and service-calls.log. It is never removed automatically: a generic process receipt
 * cannot prove that every descendant exited (link-real-common.mjs). Delete it when you are done.
 *
 * This is current-main development evidence on Linux only. It is not a packaged first run, installation, service,
 * live pairing, live reconnect, production Quit, macOS or Windows acceptance.
 */
const desktop = resolve(import.meta.dirname, "..");
const repo = resolve(desktop, "..");
const server = join(repo, "server");
const dist = join(desktop, "dist");
const BINARY_ARGS = ["build", "-trimpath", "-o"];
// The owned-group observer is a fresh Node process that scans /proc; closeGrace bounds it. It answers as soon as the group
// is empty, so a generous bound only matters on a loaded computer, where a short one fails before the first scan.
const CAPTURE = Object.freeze({ terminateGrace: 2_000, closeGrace: 15_000 });

function refuse(reason) {
  console.error(`link-real: refused: ${reason}`);
  process.exit(2);
}

async function findGo() {
  for (const directory of (process.env.PATH ?? "").split(delimiter)) {
    if (directory && await exists(join(directory, "go"))) return realpath(join(directory, "go"));
  }
  return undefined;
}

function processSummary(result) {
  return {
    argv: [result.executable, ...result.args], code: result.code, signal: result.signal, error: result.error, timedOut: result.timedOut,
    closeTimedOut: result.closeTimedOut, escalationError: result.escalationError, closed: result.closed, groupEmpty: result.groupEmpty,
    group: result.group, startedAt: result.startedAt, endedAt: result.endedAt,
  };
}

function scenarioLine(scenario, receipt) {
  const step = receipt?.scenarios?.find(item => item?.name === scenario.name);
  const spawns = step ? (receipt.spawns ?? []).slice(step.spawnBefore, step.spawnAfter) : [];
  const detail = spawns.map(item => `persona-link ${(item.args ?? []).join(" ")} → exit ${item.code}${item.code !== 0 && item.stderr?.trim() ? ` (${item.stderr.trim().split("\n")[0]})` : ""}`).join("; ");
  return `  ${scenario.ok ? "PASS" : "FAIL"} ${scenario.name}: ${detail || "no real CLI process observed"}${scenario.ok ? "" : ` — ${scenario.failures.join("; ")}`}`;
}

async function main() {
  if (process.platform !== "linux") refuse("Linux only: link-real-common observes process groups through /proc and replaces systemctl, the Linux user service manager");
  if (!process.env.DISPLAY && !process.env.WAYLAND_DISPLAY) refuse("a display server is required; on a headless computer run it under `xvfb-run -a`");
  if (process.env.WAYLAND_DISPLAY) {
    try { waylandRuntimeDir(process.env.WAYLAND_DISPLAY, process.env.XDG_RUNTIME_DIR); } catch (error) { refuse(error.message); }
  }
  for (const name of DIST_FILES) if (!await exists(join(dist, name))) refuse("desktop/dist is missing; run `npm --prefix desktop run test:link-real`, which builds it first");
  const go = await findGo();
  if (!go) refuse("Go is required to build persona-link from this checkout");

  const runID = randomUUID();
  const run = await mkdtemp(join(await realpath(tmpdir()), "persona-link-real-"));
  const home = join(run, "home");
  const binary = join(home, ".persona", "bin", "persona-link");
  const receiptFile = join(run, "receipt.json");
  const privatePaths = [repo, server, desktop, go];
  const artifacts = ["receipt.json"];
  try {
    for (const directory of [join(home, ".persona", "bin"), join(run, "bin"), join(run, "tmp"), join(run, "profile")]) {
      await mkdir(directory, { recursive: true, mode: 0o700 });
    }
    const serviceLog = join(run, "service-calls.log");
    await writeSystemctlDouble(join(run, "bin", "systemctl"), serviceLog);

    console.log("link-real: building persona-link from server/cmd/persona-link …");
    const build = await runCaptured(go, [...BINARY_ARGS, binary, "."], { ...CAPTURE, cwd: join(server, "cmd", "persona-link"), timeout: 600_000 });
    if (build.code !== 0 || !await exists(binary)) throw new Error(`go build failed (exit ${build.code}): ${build.stderr.slice(-4000)}`);
    const buildInfo = await runCaptured(go, ["version", "-m", binary], { ...CAPTURE, cwd: server, timeout: 60_000 });
    const head = await runCaptured("git", ["-C", repo, "rev-parse", "HEAD"], { ...CAPTURE, timeout: 300_000 });
    const changes = await runCaptured("git", ["-C", repo, "status", "--porcelain", "--", "server", "desktop"], { ...CAPTURE, timeout: 300_000 });
    const source = {
      head: head.stdout.trim(),
      changedPaths: changes.stdout.split("\n").filter(Boolean).length,
      build: parseBuildInfo(buildInfo.stdout),
    };

    const goDigest = await fileDigest(go);
    const expected = {
      runID,
      binary: await fileDigest(binary),
      electron: await fileDigest(electron),
      go: goDigest,
      dist: Object.fromEntries(await Promise.all(DIST_FILES.map(async name => [digestKey(name), await fileDigest(join(dist, name))]))),
      scripts: Object.fromEntries(await Promise.all(SCRIPT_FILES.map(async name => [digestKey(name), await fileDigest(join(import.meta.dirname, name))]))),
    };

    console.log("link-real: driving the production setup window …");
    const env = linkRealEnvironment({
      run, runID, goDigest, display: process.env.DISPLAY, xauthority: process.env.XAUTHORITY,
      waylandDisplay: process.env.WAYLAND_DISPLAY, xdgRuntimeDir: process.env.XDG_RUNTIME_DIR,
    });
    if (env.XDG_RUNTIME_DIR) privatePaths.push(env.XDG_RUNTIME_DIR);
    // What the CLI's status sees: with no systemd it never asks systemctl (serviceVerdict).
    const systemdBooted = await exists("/run/systemd/system");
    const electronArgs = [`--user-data-dir=${join(run, "profile")}`, "--disable-gpu", join(import.meta.dirname, "link-real-main.mjs"), "--desktop-link-real"];
    const electronRun = await runCaptured(electron, electronArgs, { ...CAPTURE, cwd: desktop, env, timeout: 180_000 });
    await writeFile(join(run, "electron.log"), sanitize(`${electronRun.stdout}\n--- stderr ---\n${electronRun.stderr}`, run, privatePaths), { mode: 0o600 });
    artifacts.push("electron.log");

    let entry;
    try { entry = JSON.parse(await readFile(join(run, "electron.json"), "utf8")); artifacts.push("electron.json"); } catch { entry = undefined; }
    const service = serviceVerdict(await readServiceCalls(serviceLog), { systemdBooted });
    artifacts.push("service-calls.log");
    const provenance = entry?.provenance ? { ...entry.provenance, source } : undefined;
    const captured = [build, buildInfo, head, changes, electronRun];
    const processReceipt = receiptVerdict({ commands: captured, provenance, expectedProvenance: expected, cleanup: { ok: false } });
    const scenarios = scenarioVerdicts(entry, { pairStdinDigest: digest(INVALID_PAIR_STDIN) });
    const sandbox = sandboxVerdict(entry?.sandbox);
    const boundary = boundaryVerdict(entry?.boundary);
    const verdict = overallVerdict({ processReceipt, service, scenarios, sandbox, boundary, entryError: entry ? entry.error : "the Electron entry wrote no receipt" });

    // The Electron entry sanitized its own record against this run root; only this process's observations are sanitized
    // here, since a second pass would read the entry's `<run>/home/…` as a new local path. The check below is the net.
    const clean = value => sanitizeJSON(value, run, privatePaths);
    const result = {
      schema: 1,
      runID,
      ok: verdict.ok,
      verdict: `Real Link setup bridge: ${verdict.ok ? "PASS" : "FAIL"}`,
      failures: verdict.failures,
      scope: "Current-checkout development path on Linux: production setup renderer, preload, setup IPC and link.ts with the real persona-link built from source. Not a packaged first run, installation, service, live pairing, live reconnect, production Quit, macOS or Windows acceptance.",
      source: clean(source),
      provenance: { expected, observed: provenance ? { ...entry.provenance, source: clean(source) } : undefined },
      commands: clean(captured.map(processSummary)),
      sandbox: { ...sandbox, evidence: entry?.sandbox },
      boundary: { ...boundary, evidence: entry?.boundary },
      service: clean(service),
      timeouts: { cli: "link.ts: 120 s, then SIGTERM and SIGKILL after 2 s (production)", electron: "180 s for the whole Electron run, 150 s inside the entry", build: "600 s", git: "300 s each: a status of the whole tree on a loaded computer took over 60 s" },
      scenarios: scenarios.map(scenario => {
        const step = entry?.scenarios?.find(item => item?.name === scenario.name);
        return {
          ...scenario,
          step,
          ipc: step ? (entry.ipc ?? []).slice(step.ipcBefore, step.ipcAfter) : [],
          spawns: step ? (entry.spawns ?? []).slice(step.spawnBefore, step.spawnAfter) : [],
        };
      }),
      processReceipt,
      cleanup: { ok: false, removed: false, reason: "a generic process receipt never authorizes removing the run root; delete it yourself" },
      artifacts,
    };
    await atomicWriteJSON(receiptFile, result);
    await assertSensitiveTextAbsent(artifacts.map(name => join(run, name)), [homedir(), repo, run, env.XDG_RUNTIME_DIR]);

    for (const scenario of scenarios) console.log(scenarioLine(scenario, entry));
    for (const failure of verdict.failures.filter(item => !scenarios.some(scenario => item.startsWith(`${scenario.name}: `)))) console.log(`  FAIL ${failure}`);
    console.log(`link-real: ${result.verdict} — receipt ${receiptFile} (run root kept; delete it when done)`);
    process.exitCode = verdict.ok ? 0 : 1;
  } catch (error) {
    await writeFailureReceipt(receiptFile, { runID, error, artifacts, run, paths: privatePaths }).catch(async () => {
      await atomicWriteJSON(receiptFile, { schema: 1, ok: false, verdict: "Development receipt contract: FAIL", error: "Receipt publication failed" });
    });
    console.error(`link-real: Real Link setup bridge: FAIL — ${sanitize(error instanceof Error ? error.message : String(error), run, privatePaths)}`);
    console.error(`link-real: failure receipt ${receiptFile} (run root kept)`);
    process.exitCode = 1;
  }
}

await main();
