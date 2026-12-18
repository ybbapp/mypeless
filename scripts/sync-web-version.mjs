#!/usr/bin/env node
import { readFileSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const rootDir = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const mygoPath = resolve(rootDir, 'mygo.json');
const workerPath = resolve(rootDir, 'web/stream/worker.js');
const micHtmlPath = resolve(rootDir, 'web/stream/public/mic.html');

function todayYYYYMMDD(date = new Date()) {
  const y = String(date.getFullYear());
  const m = String(date.getMonth() + 1).padStart(2, '0');
  const d = String(date.getDate()).padStart(2, '0');
  return `${y}${m}${d}`;
}

function resolveBuildDate() {
  const envDate = (process.env.BUILD_DATE ?? '').trim();
  if (!envDate) return todayYYYYMMDD();
  if (!/^\d{8}$/.test(envDate)) {
    throw new Error(`Invalid BUILD_DATE "${envDate}": expected YYYYMMDD`);
  }
  return envDate;
}

function replaceOnce(content, pattern, replacement, label, filePath) {
  if (!pattern.test(content)) {
    throw new Error(`Could not find ${label} in ${filePath}`);
  }
  return content.replace(pattern, replacement);
}

const mygo = JSON.parse(readFileSync(mygoPath, 'utf8'));
const appVersion = typeof mygo.version === 'string' ? mygo.version.trim() : '';
if (!/^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$/.test(appVersion)) {
  throw new Error(`Invalid version "${appVersion}" in mygo.json`);
}

const checkOnly = process.argv.includes('--check');
const buildDate = resolveBuildDate();
const webVersion = `${appVersion}.${buildDate}`;
const headerLabel = `v${appVersion}`;
const footerLabel = `Web v${appVersion} (${buildDate})`;

const workerSource = readFileSync(workerPath, 'utf8');
const workerMatch = workerSource.match(/export const WEB_APP_VERSION = '([^']+)';/);
if (!workerMatch) {
  throw new Error(`Could not find WEB_APP_VERSION in ${workerPath}`);
}

const micHtml = readFileSync(micHtmlPath, 'utf8');

if (checkOnly) {
  const currentWebVersion = workerMatch[1];
  const parsed = currentWebVersion.match(/^(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)\.(\d{8})$/);
  if (!parsed || parsed[1] !== appVersion) {
    console.error(`Web version drift: worker.js has "${currentWebVersion}", mygo.json has "${appVersion}"`);
    process.exit(1);
  }
  const currentDate = parsed[2];
  const expectedHeader = `v${appVersion}`;
  const expectedFooter = `Web v${appVersion} (${currentDate})`;
  const checks = [
    [new RegExp(`<meta name="mypeless-web-version" content="${escapeRegExp(currentWebVersion)}">`), 'meta[name="mypeless-web-version"]'],
    [new RegExp(`/style\\.css\\?v=${escapeRegExp(currentWebVersion)}"`), 'style.css?v='],
    [new RegExp(`/app\\.js\\?v=${escapeRegExp(currentWebVersion)}"`), 'app.js?v='],
    [new RegExp(`id="header-version"[^>]*>${escapeRegExp(expectedHeader)}<`), '#header-version'],
    [new RegExp(`id="remote-version-footer"[^>]*>${escapeRegExp(expectedFooter)}<`), '#remote-version-footer'],
    [new RegExp(`id="drawer-version"[^>]*>${escapeRegExp(expectedFooter)}<`), '#drawer-version'],
  ];
  for (const [re, label] of checks) {
    if (!re.test(micHtml)) {
      console.error(`Web version drift in mic.html: ${label} does not match ${currentWebVersion}`);
      process.exit(1);
    }
  }
  console.log(`Web version OK: ${currentWebVersion} (${expectedFooter})`);
  process.exit(0);
}

const nextWorker = replaceOnce(
  workerSource,
  /export const WEB_APP_VERSION = '[^']+';/,
  `export const WEB_APP_VERSION = '${webVersion}';`,
  'WEB_APP_VERSION',
  workerPath,
);

let nextMicHtml = micHtml;
nextMicHtml = replaceOnce(
  nextMicHtml,
  /(<meta name="mypeless-web-version" content=")[^"]+(">)/,
  `$1${webVersion}$2`,
  'meta[name="mypeless-web-version"]',
  micHtmlPath,
);
nextMicHtml = replaceOnce(
  nextMicHtml,
  /(href="\/style\.css\?v=)[^"]+(")/,
  `$1${webVersion}$2`,
  'style.css?v=',
  micHtmlPath,
);
nextMicHtml = replaceOnce(
  nextMicHtml,
  /(src="\/app\.js\?v=)[^"]+(")/,
  `$1${webVersion}$2`,
  'app.js?v=',
  micHtmlPath,
);
nextMicHtml = replaceOnce(
  nextMicHtml,
  /(id="header-version"[^>]*>)[^<]+(<\/span>)/,
  `$1${headerLabel}$2`,
  '#header-version',
  micHtmlPath,
);
nextMicHtml = replaceOnce(
  nextMicHtml,
  /(id="remote-version-footer"[^>]*>)[^<]+(<\/p>)/,
  `$1${footerLabel}$2`,
  '#remote-version-footer',
  micHtmlPath,
);
nextMicHtml = replaceOnce(
  nextMicHtml,
  /(id="drawer-version"[^>]*>)[^<]+(<\/p>)/,
  `$1${footerLabel}$2`,
  '#drawer-version',
  micHtmlPath,
);

if (nextWorker !== workerSource) writeFileSync(workerPath, nextWorker, 'utf8');
if (nextMicHtml !== micHtml) writeFileSync(micHtmlPath, nextMicHtml, 'utf8');

console.log(`Synced web version to ${webVersion} (${footerLabel})`);

function escapeRegExp(str) {
  return str.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}
