import { statSync } from 'node:fs'
import { dirname } from 'node:path/posix'
import { pathToFileURL } from 'node:url'

// Keep the default local run on the full list of pinned engines.
export function selectEngines(engines, shard = 'all') {
  if (shard === 'all') return engines
  if (!['opencode-1', 'opencode-2'].includes(shard) ||
      engines.some(engine => !/^[12]\./.test(engine.version))) {
    throw new Error('Unknown OpenCode shard or unassigned engine major version')
  }
  const selected = engines.filter(engine => shard === 'opencode-' + engine.version.split('.')[0])
  if (!selected.length) throw new Error('Empty OpenCode shard')
  return selected
}

// Use source bytes as a deterministic cost estimate, with path and shard index breaking ties.
export function antigravityFiles(files, shard) {
  const index = ['antigravity-1', 'antigravity-2'].indexOf(shard)
  if (index < 0 || files.length < 2) throw new Error('Invalid or empty Antigravity shard')
  const groups = [[], []]
  const loads = [0, 0]
  for (const { path, size } of [...files].sort((a, b) => b.size - a.size || (a.path < b.path ? -1 : 1))) {
    const target = loads[0] <= loads[1] ? 0 : 1
    groups[target].push(path)
    loads[target] += Math.max(size, 1)
  }
  return groups[index].sort()
}

export function integrationDirs(packages, shard) {
  if (shard !== 'all' && shard !== 'sdk-and-integrations') throw new Error('Unknown integration shard')
  return packages.map(dirname).filter(dir => shard === 'all' || dir !== 'integrations/antigravity')
}

// The shell expands the same glob as the package's test command.
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [, , shard, ...paths] = process.argv
  const selected = shard.startsWith('antigravity-')
    ? antigravityFiles(paths.map(path => ({ path, size: statSync(path).size })), shard)
    : integrationDirs(paths, shard)
  for (const path of selected) process.stdout.write(path + '\0')
}
