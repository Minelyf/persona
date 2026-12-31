// CI opts into Vitest's native file sharding. A plain local npm test stays complete.
// The small Node regression set has no shard option of its own, so it belongs to the first lane only.
export function vitestWorkerArgs(value = process.env.PERSONA_WEB_VITEST_MAX_WORKERS, extraArgs = []) {
  if (value === undefined || value === "") return [];
  if (!/^[1-9]\d*$/.test(value) || !Number.isSafeInteger(Number(value))) {
    throw new Error(`PERSONA_WEB_VITEST_MAX_WORKERS must be a positive integer; got ${JSON.stringify(value)}`);
  }
  const hasExplicit = extraArgs.some((arg) => /^--(?:maxWorkers|max-workers)(?:=|$)/.test(arg));
  return hasExplicit ? [] : [`--maxWorkers=${value}`];
}

export function vitestShard(value = process.env.PERSONA_WEB_TEST_SHARD) {
  if (value === undefined || value === "") return { args: [], nodeTests: true };
  const match = /^([1-9]\d*)\/([1-9]\d*)$/.exec(value);
  const index = Number(match?.[1]);
  const count = Number(match?.[2]);
  if (!Number.isSafeInteger(index) || !Number.isSafeInteger(count) || index > count) {
    throw new Error(`PERSONA_WEB_TEST_SHARD must be <index>/<count> with 1 <= index <= count; got ${JSON.stringify(value)}`);
  }
  return { args: [`--shard=${index}/${count}`], nodeTests: index === 1 };
}
