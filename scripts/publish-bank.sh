#!/usr/bin/env bash
# Usage: ./scripts/publish-bank.sh VERSION [BANK_PATH]
# Publish data only, without switching branches or touching the project index.
set -euo pipefail

if [[ $# -lt 1 || $# -gt 2 || ! $1 =~ ^[1-9][0-9]*$ ]]; then
  echo '用法：./scripts/publish-bank.sh 版本号 [统一指纹库路径]' >&2
  exit 2
fi

project=$(cd "$(dirname "$0")/.." && pwd)
input=${2:-"$project/data/local/unified_bank.json"}
tmp=$(mktemp -d "${TMPDIR:-/tmp}/modeldetector-bank.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
cp -- "$input" "$tmp/unified_bank.json"
cd "$project"
go run ./cmd/modeldetector bank-manifest --input "$tmp/unified_bank.json" --version "$1" > "$tmp/manifest.json"

url=$(git remote get-url --push origin)
name=$(git config user.name || git log -1 --format=%an)
email=$(git config user.email || git log -1 --format=%ae)
git_options=(--git-dir="$tmp/repo.git" -c user.name="$name" -c user.email="$email")
case "$url" in
  https://github.com/shymee08/ModelDetector|https://github.com/shymee08/ModelDetector.git)
    if gh auth status --hostname github.com >/dev/null 2>&1; then
      git_options+=(-c credential.helper= -c 'credential.helper=!gh auth git-credential')
    fi ;;
  git@github.com:shymee08/ModelDetector.git|/*) ;;
  *) echo '请确认 origin 指向 shymee08/ModelDetector，且地址不包含密钥。' >&2; exit 1 ;;
esac

git init --bare --quiet "$tmp/repo.git"
bank_git() {
  git "${git_options[@]}" "$@"
}
bank_git remote add origin "$url"
ref=refs/heads/fingerprints
head=$(bank_git ls-remote --refs origin "$ref")
commit_args=(-m "Publish fingerprint bank v$1")
if [[ -n "$head" ]]; then
  bank_git fetch --quiet --depth=1 --no-tags origin "$ref"
  commit_args+=(-p FETCH_HEAD)
  bank_git show FETCH_HEAD:manifest.json > "$tmp/previous.json"
fi

node - "$tmp" <<'JS'
const fs = require('node:fs');
const dir = process.argv[2];
function fail(reason) { console.error(reason); process.exit(1); }
function load(file) {
  let data;
  try { data = JSON.parse(fs.readFileSync(dir + '/' + file, 'utf8')); }
  catch { fail('无法读取指纹库版本清单'); }
  if (data?.format !== 1 || !Number.isSafeInteger(data.version) || data.version < 1 ||
      !/^[0-9a-f]{64}$/.test(data.sha256)) fail('版本清单无效，已取消发布');
  return data;
}
const next = load('manifest.json');
if (fs.existsSync(dir + '/previous.json')) {
  const prev = load('previous.json');
  if (next.version <= prev.version) fail('新版本必须大于 ' + prev.version);
  if (next.sha256 === prev.sha256) fail('指纹库内容没有变化');
} else if (next.version !== 1) fail('首次发布必须使用版本 1');
JS

# Explicit blobs exclude training samples, local configuration, and line-ending filters.
manifest=$(bank_git hash-object -w --no-filters "$tmp/manifest.json")
bank=$(bank_git hash-object -w --no-filters "$tmp/unified_bank.json")
tree=$(printf '100644 blob %s\tmanifest.json\n100644 blob %s\tunified_bank.json\n' "$manifest" "$bank" | bank_git mktree)
commit=$(bank_git commit-tree "$tree" "${commit_args[@]}")
# A concurrent publisher advancing the branch causes a normal non-fast-forward rejection.
bank_git push origin "$commit:$ref"
