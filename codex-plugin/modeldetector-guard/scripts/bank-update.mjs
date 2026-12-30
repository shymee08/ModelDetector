import { execFile, spawn } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { mkdir, readFile, rename, stat, unlink, writeFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { digest } from './state.mjs';
import { isEntrypoint } from './entrypoint.mjs';

const source = 'https://api.github.com/repositories/1517440752/contents/';
const worker = fileURLToPath(import.meta.url);
const interval = 24 * 60 * 60 * 1000;
const maxBank = 32 << 20, maxManifest = 16384;
const cachePath = (directory) => path.join(directory, '_bank', 'current');
const checkedPath = (directory) => path.join(directory, '_bank', 'checked');
const autoEnabled = () => process.env.MODELDETECTOR_AUTO_UPDATE !== '0' && !process.env.NODE_TEST_CONTEXT;

function manifestFrom(bytes) {
  const m = JSON.parse(bytes);
  if (m.format !== 1 || !Number.isSafeInteger(m.version) || m.version < 1 || m.version > 2147483647
      || !Number.isSafeInteger(m.size) || m.size <= 0 || m.size > maxBank
      || !Number.isSafeInteger(m.model_count) || m.model_count < 2 || m.model_count > 1024
      || typeof m.built_at !== 'string' || !Number.isFinite(Date.parse(m.built_at))
      || typeof m.sha256 !== 'string' || !/^[a-f0-9]{64}$/.test(m.sha256)) throw new Error('Invalid fingerprint manifest');
  return m;
}

function verifiedBank(bytes, m) {
  if (bytes.length !== m.size || digest(bytes) !== m.sha256) throw new Error('Fingerprint checksum mismatch');
  const bank = JSON.parse(bytes), portable = bank.v6_portable;
  const ids = new Set(bank.models?.map(model => model.id));
  if (bank.schema !== 'absolute-dominance-v6-bank' || portable?.schema !== 'absolute_dominance_v6.portable.1'
      || bank.built_at !== m.built_at || bank.models.length !== m.model_count || ids.size !== m.model_count
      || bank.models.some(({ id, counts }) => typeof id !== 'string' || !id.trim() || !Array.isArray(counts) || counts.length !== 355)
      || portable.M !== m.model_count || !Array.isArray(portable.present_sources)
      || portable.present_sources.length !== ids.size || portable.present_sources.some((id, index) => id !== bank.models[index].id)) {
    throw new Error('Incompatible fingerprint bank');
  }
  return bank;
}

// One atomic replacement binds the exact downloaded bytes to their manifest.
let lastCache;
async function cached(directory) {
  const file = cachePath(directory);
  try {
    const info = await stat(file);
    if (!info.isFile() || info.size > maxBank + maxManifest + 1) return;
    const signature = [file, info.ino, info.size, info.ctimeMs, info.mtimeMs].join(':');
    if (signature === lastCache?.signature) return lastCache;
    const bytes = await readFile(file), split = bytes.indexOf(10);
    if (split < 1 || split > maxManifest) return;
    const manifest = manifestFrom(bytes.subarray(0, split));
    const bank = verifiedBank(bytes.subarray(split + 1), manifest);
    return lastCache = { signature, manifest, bank };
  } catch { return undefined; } // Missing, unreadable or corrupt cache: use the verified bundle.
}

async function due(directory) {
  const checked = await stat(checkedPath(directory)).catch(() => null);
  return !checked || Math.abs(Date.now() - checked.mtimeMs) >= interval;
}

let lastAttempt;
// Hooks only touch local files. A detached, bounded process performs all network I/O.
export async function activeBank(directory, bundled) {
  const version = bundled.metadata.bankVersion ?? 1;
  // Avoid re-spawning every dashboard refresh if the data directory is read-only.
  if (directory && autoEnabled() && (lastAttempt?.directory !== directory || Date.now() - lastAttempt.time >= interval)
      && await due(directory)) {
    lastAttempt = { directory, time: Date.now() };
    try {
      const child = spawn(process.execPath, [worker, directory], {
        cwd: path.dirname(worker), detached: true, windowsHide: true, stdio: 'ignore',
      });
      child.on('error', () => {});
      child.unref();
    } catch { /* A sandbox may forbid spawning. Scoring remains local. */ }
  }
  const local = directory && await cached(directory);
  if (!local || local.manifest.version <= version) {
    return { ...bundled, metadata: { ...bundled.metadata, bankVersion: version, bankSource: 'bundled' } };
  }
  const { bank, manifest } = local;
  return { ...bundled, bank, metadata: {
    ...bundled.metadata, bankVersion: manifest.version, bankSource: 'github',
    bankPath: 'shymee08/ModelDetector@fingerprints/unified_bank.json',
    bankSha256: manifest.sha256, bankBuiltAt: bank.built_at, modelCount: bank.models.length,
  } };
}

async function githubToken() {
  const token = process.env.GH_TOKEN || process.env.GITHUB_TOKEN;
  if (token) return token;
  const { stdout } = await promisify(execFile)('gh', ['auth', 'token', '--hostname', 'github.com'],
    { timeout: 4000, maxBuffer: 8192, windowsHide: true });
  return stdout.trim();
}

export async function refreshBank(directory, { request = fetch, token } = {}) {
  const folder = path.dirname(cachePath(directory)), lock = path.join(folder, 'check.lock');
  await mkdir(folder, { recursive: true, mode: 0o700 });
  // Serialize checks from concurrent hook workers. Recover after an interrupted check.
  const lease = await stat(lock).catch(() => null);
  if (lease && Date.now() - lease.mtimeMs > 300000) await unlink(lock);
  try { await writeFile(lock, '', { flag: 'wx', mode: 0o600 }); }
  catch (error) { if (error.code === 'EEXIST') return; throw error; }
  const temp = path.join(folder, randomUUID() + '.tmp');
  try {
    if (!await due(directory)) return;
    await writeFile(checkedPath(directory), '', { mode: 0o600 });
    const auth = token ?? await githubToken();
    if (!auth) return;
    const get = async (file, limit) => {
      const response = await request(source + file + '?ref=fingerprints', {
        headers: { Accept: 'application/vnd.github.raw+json', Authorization: 'Bearer ' + auth },
        redirect: 'error', signal: AbortSignal.timeout(20000),
      });
      if (!response.ok) throw new Error('Fingerprint download failed');
      const chunks = [];
      let total = 0;
      for await (const chunk of response.body) {
        total += chunk.length;
        if (total > limit) throw new Error('Fingerprint download exceeds size limit');
        chunks.push(chunk);
      }
      return Buffer.concat(chunks);
    };
    const manifest = manifestFrom(await get('manifest.json', maxManifest));
    const bundled = JSON.parse(await readFile(new URL('../assets/provenance.json', import.meta.url)));
    const current = await cached(directory);
    if (manifest.version <= Math.max(bundled.bankVersion ?? 1, current?.manifest.version ?? 0)) return;
    const bytes = await get('unified_bank.json', manifest.size);
    const bank = verifiedBank(bytes, manifest);
    // Check compatibility with the installed scorer before activating a new bank.
    const { analyzeGlobalOutputs } = await import('./fingerprint-core.mjs');
    const input = { text: Array.from({ length: 300 }, (_, i) => (i * 37) % 355 + 1).join(',') };
    const { results } = analyzeGlobalOutputs([input], bank);
    if (results.some(result => !Number.isFinite(result.probability))) throw new Error('Invalid fingerprint scores');
    await writeFile(temp, Buffer.concat([Buffer.from(JSON.stringify(manifest) + '\n'), bytes]), { flag: 'wx', mode: 0o600 });
    await rename(temp, cachePath(directory));
  } finally {
    await unlink(temp).catch(() => {});
    await unlink(lock).catch(() => {});
  }
}

if (isEntrypoint(import.meta) && process.argv[2] && autoEnabled()) {
  // Never surface credential-helper diagnostics or request headers through a hook.
  await refreshBank(process.argv[2]).catch(() => {});
}
