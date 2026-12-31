// Real-engine contracts use verified native executables and fake local models.
// No package lifecycle scripts, login, or provider credentials are used.
import { createHash } from 'node:crypto'
import { mkdtemp, writeFile, rm, chmod } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { promisify } from 'node:util'
import { execFile } from 'node:child_process'

const run = promisify(execFile)
// Every engine in integrations/opencode/lib/supervision.js VERIFIED_POLICY_VERSIONS is pinned here: the
// supervision capability is advertised only for a version these contracts pass on.
const engines = [
  { version: '1.19.6', url: 'https://registry.npmjs.org/opencode-linux-x64/-/opencode-linux-x64-1.19.6.tgz',
    algorithm: 'sha512', encoding: 'base64', digest: 'SUQS023u46+2+wMUej1Cm8VSFpHUd2c6cO4m2r7suRaCgrdIjR1iXr7ebl31xb/gHzaYS65xnj1fxRqHpzhU1A==',
    member: 'package/bin/opencode' },
  // 2.x is published as a GitHub release asset rather than an npm package.
  { version: '2.5.1', url: 'https://github.com/sst/opencode/releases/download/v2.5.1/opencode-linux-x64.tar.gz',
    algorithm: 'sha256', encoding: 'hex', digest: '44fb9fb3de611c98ea42a1f5b5fc016952044f69afafd392b86f867b64291def',
    member: 'opencode' },
]
const tests = ['integrations/opencode/test/real-acp-isolation.test.js', 'integrations/opencode/test/real-acp-policy.test.js', 'integrations/opencode/test/real-acp-policy-guards.test.js', 'integrations/opencode/test/tools.test.js']

function parseArgs(argv) {
  let version = process.env.OPENCODE_CONTRACT_ONLY_VERSION || ''
  let shard = process.env.OPENCODE_CONTRACT_SHARD || ''
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i]
    if (arg === '--version' && i + 1 < argv.length) {
      version = argv[++i]
    } else if (arg.startsWith('--version=')) {
      version = arg.slice('--version='.length)
    } else if (arg === '--shard' && i + 1 < argv.length) {
      shard = argv[++i]
    } else if (arg.startsWith('--shard=')) {
      shard = arg.slice('--shard='.length)
    } else {
      throw new Error(`Unknown opencode-contract argument: ${arg}`)
    }
  }
  return { version: version.trim(), shard: shard.trim() }
}

function selectEnginesAndTests({ version, shard }) {
  let selectedEngines = engines
  if (version) {
    selectedEngines = engines.filter((engine) => engine.version === version)
    if (selectedEngines.length === 0) {
      const known = engines.map((engine) => engine.version).join(', ')
      throw new Error(`Unknown OpenCode contract version ${version}; expected one of: ${known}`)
    }
  }
  let selectedTests = tests
  if (shard) {
    const match = /^(\d+)\/(\d+)$/.exec(shard)
    if (!match) {
      throw new Error(`Invalid OpenCode contract shard ${shard}; expected <index>/<total> (e.g. 1/2)`)
    }
    const index = Number(match[1])
    const total = Number(match[2])
    if (total < 1 || index < 1 || index > total) {
      throw new Error(`Invalid OpenCode contract shard ${shard}; index must be within 1..${total}`)
    }
    selectedTests = tests.filter((_, i) => (i % total) === (index - 1))
  }
  return { selectedEngines, selectedTests }
}

const { selectedEngines, selectedTests } = selectEnginesAndTests(parseArgs(process.argv.slice(2)))
if (process.platform !== 'linux' || process.arch !== 'x64') {
  process.stdout.write('SKIP pinned OpenCode native contract: Linux x64 only; portable runtime tests still apply\n')
  process.exit(0)
}
// Run selected pinned OpenCode versions concurrently (each uses its own isolated temp directory and HOME)
// while printing their outputs deterministically in engine declaration order.
async function runEngine(engine) {
  const chunks = []
  const directory = await mkdtemp(join(tmpdir(), 'persona-opencode-contract-'))
  try {
    const response = await fetch(engine.url, { signal: AbortSignal.timeout(120_000) })
    if (!response.ok) throw new Error(`OpenCode ${engine.version} download failed: HTTP ${response.status}`)
    const bytes = Buffer.from(await response.arrayBuffer())
    if (createHash(engine.algorithm).update(bytes).digest(engine.encoding) !== engine.digest) throw new Error(`OpenCode ${engine.version} integrity mismatch`)
    const archive = join(directory, 'engine.tgz')
    await writeFile(archive, bytes)
    await run('tar', ['-xzf', archive, '-C', directory, engine.member])
    const bin = join(directory, engine.member)
    await chmod(bin, 0o700)
    chunks.push({ stream: 'stdout', text: `# OpenCode ${engine.version}\n` })
    // The tests create a separate HOME and remove all provider credentials.
    const child = await run(process.execPath, ['--test', ...selectedTests], {
      cwd: resolve(process.cwd()), env: { ...process.env, OPENCODE_CONTRACT_BIN: bin, OPENCODE_CONTRACT_VERSION: engine.version }, timeout: 240_000, maxBuffer: 4 * 1024 * 1024,
    })
    if (child.stdout) chunks.push({ stream: 'stdout', text: child.stdout })
    if (child.stderr) chunks.push({ stream: 'stderr', text: child.stderr })
    return { engine, chunks, error: null }
  } catch (error) {
    if (error.stdout) chunks.push({ stream: 'stdout', text: error.stdout })
    if (error.stderr) chunks.push({ stream: 'stderr', text: error.stderr })
    return { engine, chunks, error }
  } finally {
    await rm(directory, { recursive: true, force: true })
  }
}

const results = await Promise.all(selectedEngines.map(runEngine))
let firstError = null
for (const result of results) {
  for (const chunk of result.chunks) {
    (chunk.stream === 'stderr' ? process.stderr : process.stdout).write(chunk.text)
  }
  if (result.error && !firstError) firstError = result.error
}
if (firstError) throw firstError
