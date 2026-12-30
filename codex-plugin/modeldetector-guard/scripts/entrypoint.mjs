import { realpathSync } from 'node:fs';
import path from 'node:path';

// Older Node versions lack import.meta.main. Resolve both names to handle
// macOS symlinks and Windows short or case-normalized temporary paths.
export function isEntrypoint(meta) {
  if (typeof meta.main === 'boolean') return meta.main;
  if (!process.argv[1]) return false;
  try {
    return path.relative(realpathSync.native(process.argv[1]), realpathSync.native(new URL(meta.url))) === '';
  } catch {
    return false;
  }
}
