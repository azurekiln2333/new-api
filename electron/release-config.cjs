'use strict';

const fs = require('node:fs');
const path = require('node:path');

function deriveReleaseVersion(tag, commitCount, commit) {
  if (typeof commit !== 'string' || commit.length !== 40 || !/^[a-f0-9]{40}$/.test(commit)) {
    throw new Error('Source commit must be a full 40-character lowercase hexadecimal SHA.');
  }
  if (typeof commitCount !== 'string' && typeof commitCount !== 'number') {
    throw new Error('Commit count must be an integer from 1 through 65535.');
  }
  const count = Number(commitCount);
  if (!Number.isSafeInteger(count) || count < 1 || count > 65535 || String(count) !== String(commitCount)) {
    throw new Error('Commit count must be an integer from 1 through 65535.');
  }
  if (typeof tag !== 'string' || tag.trim() !== tag) {
    throw new Error('Release tag must be a custom date/SHA tag or a stable numeric version.');
  }

  const custom = /^custom-([0-9]{4})([0-9]{2})([0-9]{2})-([a-f0-9]{7,40})$/.exec(tag);
  if (custom) {
    const year = Number(custom[1]);
    const month = Number(custom[2]);
    const day = Number(custom[3]);
    const monthday = month * 100 + day;
    const leapYear = year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0);
    const daysInMonth = [31, leapYear ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];
    if (year < 1 || year > 65535 || month < 1 || month > 12 || day < 1 ||
        day > daysInMonth[month - 1] || monthday > 65535) {
      throw new Error('Release tag date must be a real calendar date with Windows-safe version components.');
    }
    if (!commit.startsWith(custom[4])) {
      throw new Error('Release tag SHA must be a prefix of the source commit.');
    }
    return `${year}.${monthday}.${count}`;
  }

  const stable = /^v?((?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*))$/.exec(tag);
  if (!stable || stable[1].split('.').some((part) => Number(part) > 65535)) {
    throw new Error('Release tag must be a stable numeric version without leading zeros and with components at most 65535.');
  }
  return stable[1];
}

function createReleaseConfig(pkg, { tag, repository, commit, commitCount }) {
  if (typeof repository !== 'string' || repository.length > 140 || repository.trim() !== repository ||
      !/^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/.test(repository) ||
      repository.split('/').some((part) => /^\.+$/.test(part) || part.endsWith('.'))) {
    throw new Error('Repository must be a bare safe ASCII owner/repo pair.');
  }
  const version = deriveReleaseVersion(tag, commitCount, commit);
  if (!pkg || !pkg.build || typeof pkg.build !== 'object' || Array.isArray(pkg.build)) {
    throw new Error('Package must provide an electron-builder build object.');
  }

  // Clone the complete build tree so identity, entitlements and every license/resource survive.
  const config = structuredClone(pkg.build);
  config.extraMetadata = {
    ...config.extraMetadata,
    version,
    newApiReleaseTag: tag,
    newApiReleaseCommit: commit,
  };
  // Custom release tags are not SemVer tags; a generic feed avoids inferred v<version> URLs.
  // This packages feed metadata only; the desktop runtime has no automatic updater.
  config.publish = {
    provider: 'generic',
    url: `https://github.com/${repository}/releases/latest/download`,
    channel: 'latest',
  };
  config.detectUpdateChannel = false;

  const prefix = `New-API-App-${tag}`;
  config.artifactName = `${prefix}-\${os}-\${arch}.\${ext}`;
  config.win = { ...config.win, artifactName: `${prefix}-windows-\${arch}.\${ext}` };
  config.nsis = { ...config.nsis, artifactName: `${prefix}-windows-\${arch}-setup.\${ext}` };
  config.portable = { ...config.portable, artifactName: `${prefix}-windows-\${arch}-portable.\${ext}` };
  config.linux = {
    // Debian packages require a maintainer email; package author/attribution stay unchanged.
    maintainer: `${repository.split('/')[0]} <${repository.split('/')[0]}@users.noreply.github.com>`,
    ...config.linux,
    artifactName: `${prefix}-linux-\${arch}.\${ext}`,
  };
  config.mac = { ...config.mac, artifactName: `${prefix}-mac-\${arch}.\${ext}` };
  return config;
}

module.exports = { deriveReleaseVersion, createReleaseConfig };

if (require.main === module) {
  try {
    const [mode, output, ...extra] = process.argv.slice(2);
    if (mode !== 'prepare' || !output || extra.length !== 0) {
      throw new Error('Usage: node release-config.cjs prepare <output-config-file>');
    }
    const options = {
      tag: process.env.RELEASE_TAG,
      repository: process.env.GITHUB_REPOSITORY,
      commit: process.env.GITHUB_SHA,
      commitCount: process.env.COMMIT_COUNT,
    };
    const pkg = JSON.parse(fs.readFileSync(path.join(__dirname, 'package.json'), 'utf8'));
    const config = createReleaseConfig(pkg, options);
    const summary = {
      release_tag: options.tag,
      version: config.extraMetadata.version,
      commit_count: Number(options.commitCount),
    };

    // Do not touch either output until every release input has been validated.
    fs.writeFileSync(output, `${JSON.stringify(config, null, 2)}\n`, 'utf8');
    if (process.env.GITHUB_OUTPUT) {
      const values = Object.entries(summary).map(([key, value]) => `${key}=${value}\n`).join('');
      fs.appendFileSync(process.env.GITHUB_OUTPUT, values, 'utf8');
    }
    console.log(JSON.stringify(summary));
  } catch (error) {
    console.error(JSON.stringify({ error: error.message }));
    process.exitCode = 1;
  }
}
