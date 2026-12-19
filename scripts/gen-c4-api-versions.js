#!/usr/bin/env node
// Run with the source checkout of https://github.com/snap-one/docs-driverworks-api.
const { readdirSync, readFileSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { execFileSync } = require('node:child_process');

const upstream = 'https://github.com/snap-one/docs-driverworks-api';

function files(dir) {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) return files(path);
    return entry.name.endsWith('.md') ? [path] : [];
  });
}

const release = '([0-9]+\\.[0-9]+\\.[0-9]+|1\\.60)';
const availability = new RegExp(
  '^#{5,6} +(?:C4:[^ ]+ +)?(?:available +(from|in)|added +in(?: +OS)?) +' +
  release + '(?![0-9])', 'im',
);
const prose = new RegExp('^This API was added in conjunction with O\\.S\\. +' + release, 'im');
const member = /\bC4[:.]([A-Za-z_]\w*)\b/g;

// The reference writes the methods of objects a driver creates (a TCP client
// or server, a C4Ping, a url transfer) as C4:Method too. In those interfaces
// only the page that creates the object documents a C4 call.
const objectInterfaces = new Set(['14_lua_tcp_client', '15_lua_tcp_server', '23.5_ping', '35_url']);
const objectConstructors = new Set(['_1-Overview.md', '_1-CREATEPINGCLIENT.md', '_0-Header.md']);
// C4 calls filed among an object's pages.
const misfiled = new Set(['GetUname', 'GetUptime']);
// Pages written as C4 calls that aren't: callbacks Director makes into the
// driver, and the byte-order pages, whose names a controller doesn't have
// (C4:htoh_1 is nil on a controller).
const notCalls = new Set(['GetPrivateKeyPassword', 'OnBindingChanged', 'htoh_1', 'ntoh_1']);

function isCall(method, path) {
  if (notCalls.has(method)) return false;
  const [folder, file] = path.split(/[\\/]/).slice(-2);
  return !objectInterfaces.has(folder) || objectConstructors.has(file) || misfiled.has(method);
}

function declaration(text, path) {
  if (path.endsWith('/22.5_mqtt/_0-Header.md')) return ['MQTT'];
  // The URL interface's version is its own. The calls it lists as replaced
  // predate it, and the reference gives them no version of their own.
  if (path.endsWith('/35_url/_0-Header.md')) return ['url'];
  const heading = text.match(/^## +([A-Za-z_][\w\\]*)(?:\(\))? *\r?$/m)?.[1]?.replaceAll('\\', '');
  if (heading === 'GenerateCSR_RSA') return ['GenerateCSR_RSA'];
  const signature = text.match(/^### +Signature\s*\n([\s\S]*?)(?=^#{1,6} |^\| |$(?![\s\S]))/mi)?.[1];
  const calls = [...new Set([...(signature || '').matchAll(member)].map((match) => match[1]))];
  if (heading && new RegExp('\\bC4[:.]' + heading + '\\b').test(text)) {
    calls.push(heading);
  }
  return [...new Set(calls)];
}

function versionIn(text) {
  const found = text.match(availability)?.[2] || text.match(prose)?.[1];
  return found === '1.60' ? '1.6.0' : found;
}

function compare(a, b) {
  const left = a.split('.').map(Number);
  const right = b.split('.').map(Number);
  for (let i = 0; i < left.length; i++) {
    if (left[i] !== right[i]) return left[i] - right[i];
  }
  return 0;
}

function generate(checkout, revision) {
  const versions = new Map();
  const unstated = new Set();
  for (const path of files(join(checkout, 'source', 'includes')).sort()) {
    const text = readFileSync(path, 'utf8').replace(/^\uFEFF/, '');
    const version = versionIn(text);
    for (const method of declaration(text, path).filter((method) => isCall(method, path))) {
      const name = 'C4:' + method;
      if (path.endsWith('/35_url/_0-Header.md')) {
        for (const replaced of text.matchAll(/^- +`C4:(url(?:Custom|Delete|Get|Post|Put))\(\)`/gm)) {
          unstated.add('C4:' + replaced[1]);
        }
      }
      if (!version) {
        unstated.add(name);
      } else if (!versions.has(name) || compare(version, versions.get(name)) < 0) {
        versions.set(name, version);
      }
    }
  }
  // The SetTimer page states a separate introduction for its legacy timer calls.
  if (versions.has('C4:SetTimer')) {
    versions.set('C4:AddTimer', '1.6.0');
    versions.set('C4:KillTimer', '1.6.0');
  }
  if (versions.size === 0) throw new Error('No API availability declarations found');
  return {
    source: upstream,
    revision,
    versions: Object.fromEntries([...versions].sort(([a], [b]) => a < b ? -1 : a > b ? 1 : 0)),
    no_stated_version: [...unstated].filter((name) => !versions.has(name)).sort(),
  };
}

if (require.main === module) {
  const [checkout, output = 'pkg/c4api/versions.json', revisionArg] = process.argv.slice(2);
  if (!checkout) throw new Error('usage: node scripts/gen-c4-api-versions.js <upstream-checkout> [output] [revision]');
  const revision = revisionArg || execFileSync('git', ['rev-parse', 'HEAD'], { cwd: checkout, encoding: 'utf8' }).trim();
  if (!/^[a-f0-9]{40}$/.test(revision)) throw new Error('expected a full source revision');
  writeFileSync(output, JSON.stringify(generate(checkout, revision), null, 2) + '\n');
}

module.exports = { generate };
