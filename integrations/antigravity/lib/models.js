import{execFile}from"node:child_process";import{promisify,stripVTControlCharacters}from"node:util";const run=promisify(execFile);const EFFORTS=["low","medium","high","xhigh","max"];
const EFFORT_SUFFIX=new RegExp(`-(${EFFORTS.join("|")})$`);function mapModels(entries,configured=""){const seen=new Set;return entries.flatMap(entry=>{const id=entry?.modelId||entry?.id;return typeof id!="string"||!id||seen.has(id)?[]:(seen.add(id),[{id,name:entry.name||id}])}).map(model=>{const [base,effort]=model.id.split(EFFORT_SUFFIX),efforts=EFFORTS.filter(level=>seen.has(`${base}-${level}`));return{...model,default:model.id===configured||model.name===configured,efforts,...effort?{default_effort:effort}:{}}})}

const SIGNIN_TIMEOUT = "agy_signin_timeout";

async function discoverModels(bin, { env = process.env, timeout = 25e3, signal, args = [], keep, proxy } = {}) {
  signal?.throwIfAborted();
  const childArgs = [...args, "models"];
  const childEnv = { ...env, AGY_CLI_DISABLE_AUTO_UPDATE: "true" };
  if (proxy) {
    await proxy.check();
    signal?.throwIfAborted();
  }
  const launch = proxy ? proxy.command(bin, childArgs, childEnv) : { bin, args: childArgs, env: childEnv };

  const killSignal = "SIGKILL";
  const probe = run(launch.bin, launch.args, {
    env: launch.env,
    windowsHide: true,
    timeout,
    killSignal,
    maxBuffer: 1024 * 1024,
  });
  // execFile's timeout honors killSignal, but its AbortSignal path sends SIGTERM.
  const abort = () => {
    probe.child.stdout?.destroy();
    probe.child.stderr?.destroy();
    probe.child.kill(killSignal);
  };
  signal?.addEventListener("abort", abort, { once: true });
  let stdout;
  try {
    ({ stdout } = await probe);
  } catch (err) {
    signal?.throwIfAborted();
    // Windows reports an exit code for killed children. Buffer and abort errors carry string codes.
    const timedOut = err.killed && (err.code === null || typeof err.code === "number");
    const status = err.signal ? `signal ${err.signal}` : typeof err.code === "number" ? `exit code ${err.code}` : err.code;
    const duration = timeout < 1000 ? `${timeout} ms` : `${timeout / 1000} s`;
    let message = timedOut
      ? `agy models did not answer within ${duration}: the Antigravity CLI sign-in may have expired. Run agy once on this computer to sign in again.`
      : `agy models failed (${status ?? "unknown status"})`;

    let detail = stripVTControlCharacters(err.stderr ?? "").replace(/[\s\x00-\x1f\x7f]+/g, " ").trim();
    const key = String(env.GEMINI_API_KEY ?? "").trim();
    if (key) detail = detail.replaceAll(key, "***");
    if (detail.length > 200) detail = `…${detail.slice(-199)}`;
    if (detail) message += `; stderr: ${detail}`;
    throw Object.assign(new Error(message), { code: timedOut ? SIGNIN_TIMEOUT : err.code });
  } finally {
    signal?.removeEventListener("abort", abort);
  }
  signal?.throwIfAborted();
  const entries = stdout.split(/\r?\n/).flatMap(line => {
    const fields = line.trim().split(/\t+/);
    return fields.length >= 2 && /^\S+$/.test(fields[0]) ? [{ id: fields[0], name: fields[1] }] : [];
  });
  const kept = typeof keep === "function" ? entries.filter(entry => keep(entry.id)) : entries;
  if (!entries.length) throw new Error("agy models returned no models");
  if (!kept.length) throw new Error("agy models lists nothing the provider serves");
  return mapModels(kept);
}

export { EFFORT_SUFFIX, SIGNIN_TIMEOUT, discoverModels, mapModels };
