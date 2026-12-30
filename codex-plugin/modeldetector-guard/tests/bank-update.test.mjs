import assert from 'node:assert/strict';
import { mkdtemp, readFile, rm, unlink, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { refreshBank } from '../scripts/bank-update.mjs';
import { loadArtifacts, run } from '../scripts/guard.mjs';
import { digest } from '../scripts/state.mjs';

const bundled = await loadArtifacts();
const token = 'not-a-real-token';
const bank = { ...bundled.bank, built_at: '2030-01-02T00:00:00Z' };
const v2 = bundled.metadata.bankVersion + 1;

async function fixture(t) {
  const directory = await mkdtemp(path.join(tmpdir(), 'modeldetector-bank-'));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const file = path.join(directory, '_bank', 'current');
  const nextDay = () => unlink(path.join(directory, '_bank', 'checked'));
  const calls = [];
  const refresh = (candidate = bank, overrides = {}, status = 200) => {
    const bytes = Buffer.from(JSON.stringify(candidate));
    const manifest = { format: 1, version: v2, sha256: digest(bytes), size: bytes.length,
      model_count: candidate.models.length, built_at: candidate.built_at, ...overrides };
    return refreshBank(directory, { token, request: async (url, options) => {
      assert.equal(options.headers.Authorization, 'Bearer ' + token);
      assert.equal(options.headers.Accept, 'application/vnd.github.raw+json');
      assert.equal(options.redirect, 'error');
      assert.ok(options.signal instanceof AbortSignal);
      assert.match(url, /^https:\/\/api\.github\.com\/repositories\/1517440752\/contents\/(manifest|unified_bank)\.json\?ref=fingerprints$/);
      calls.push(url);
      return new Response(url.includes('manifest.json') ? JSON.stringify(manifest) : bytes, { status });
    } });
  };
  return { directory, file, nextDay, calls, refresh };
}

test('an independent bank release reaches doctor and scoring without replacing the bundle or leaking credentials', async t => {
  const { directory, file, refresh, calls, nextDay } = await fixture(t);
  await Promise.all([refresh(), refresh()]);
  assert.equal(calls.length, 2);
  await refresh();
  assert.equal(calls.length, 2);
  const { metadata, bank: active } = await loadArtifacts(directory);
  assert.equal(metadata.bankVersion, v2);
  assert.equal(metadata.bankSource, 'github');
  assert.equal(active.built_at, bank.built_at);
  assert.equal((await loadArtifacts()).metadata.bankSource, 'bundled');
  const doctor = await run(['doctor', '--data-dir', directory]);
  assert.equal(doctor.bank.bankSha256, metadata.bankSha256);
  assert.ok(!JSON.stringify(doctor).includes(token));
  assert.ok(!(await readFile(file)).includes(token));
  for (const version of [v2, v2 - 1]) {
    await nextDay();
    await refresh(bundled.bank, { version });
    assert.equal((await loadArtifacts(directory)).metadata.bankSha256, metadata.bankSha256);
  }
  assert.equal(calls.length, 4); // No second download for a matching or older release.
});

test('HTTP errors, incompatible banks and partial downloads cannot replace the previous good bank', async t => {
  const { directory, file, refresh, nextDay } = await fixture(t);
  await refresh();
  const previous = digest(await readFile(file));
  const version = v2 + 1;
  for (const args of [
    [bank, { version }, 404], [bank, { version, format: 2 }], [bank, { version, sha256: '0'.repeat(64) }],
    [bank, { version, size: 123 }], [bank, { version, size: (32 << 20) + 1 }],
    [{ ...bank, schema: 'unknown' }, { version }], [bank, { version, model_count: 1 }],
    [{ ...bank, models: bank.models.map(m => ({ ...m, id: 'duplicate' })) }, { version }],
    [{ ...bank, v6_portable: { ...bank.v6_portable, hazard: 'bad!' } }, { version }],
  ]) {
    await nextDay();
    await assert.rejects(refresh(...args));
    assert.equal(digest(await readFile(file)), previous);
  }
  await writeFile(file, 'truncated');
  assert.equal((await loadArtifacts(directory)).metadata.bankSource, 'bundled');
});
