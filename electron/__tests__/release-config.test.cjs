'use strict';

const assert = require('node:assert/strict');
const { spawnSync } = require('node:child_process');
const { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } = require('node:fs');
const { tmpdir } = require('node:os');
const path = require('node:path');
const { test } = require('node:test');
const pkg = require('../package.json');
const { deriveReleaseVersion, createReleaseConfig } = require('../release-config.cjs');

const commit = '9c7ed1f639505ab111a633c30d4dc3ef55793a1b';
const release = {
  tag: 'custom-20261212-9c7ed1f',
  repository: 'azurekiln2333/new-api',
  commit,
  commitCount: '7992',
};
const helperPath = path.resolve(__dirname, '../release-config.cjs');

// The CLI uses the same inputs and version mapping as the exported API.
const releaseEnv = {
  ...process.env,
  RELEASE_TAG: release.tag,
  GITHUB_REPOSITORY: release.repository,
  GITHUB_SHA: release.commit,
  COMMIT_COUNT: release.commitCount,
};

test('custom versions encode the calendar date and full commit count deterministically', () => {
  const cases = [
    [release.tag, '7992', '2026.1212.7992'],
    [`custom-20261212-${commit}`, 7992, '2026.1212.7992'],
    [release.tag, 7993, '2026.1212.7993'],
    ['custom-20260101-9c7ed1f', 1, '2026.101.1'],
    ['custom-20000229-9c7ed1f', 1, '2000.229.1'],
    ['custom-20240229-9c7ed1f', '65535', '2024.229.65535'],
    ['custom-00010101-9c7ed1f', 1, '1.101.1'],
    ['custom-99991231-9c7ed1f', 65535, '9999.1231.65535'],
  ];
  for (const [tag, count, expected] of cases) {
    assert.equal(deriveReleaseVersion(tag, count, commit), expected, tag);
  }
  assert.equal(deriveReleaseVersion(release.tag, '7992', commit), '2026.1212.7992');
});

test('stable numeric tags retain their version within Windows component bounds', () => {
  for (const [tag, expected] of [
    ['v1.2.3', '1.2.3'],
    ['1.2.3', '1.2.3'],
    ['v0.0.0', '0.0.0'],
    ['65535.65535.65535', '65535.65535.65535'],
  ]) {
    assert.equal(deriveReleaseVersion(tag, '7992', commit), expected, tag);
  }
});

test('invalid dates and unsupported or unsafe tags fail instead of falling back', () => {
  for (const tag of [
    'custom-20260229-9c7ed1f', 'custom-19000229-9c7ed1f',
    'custom-20260431-9c7ed1f', 'custom-20261301-9c7ed1f',
    'custom-20260001-9c7ed1f', 'custom-20260100-9c7ed1f',
    'custom-00000101-9c7ed1f', 'custom-20261212-9C7ED1F',
    'custom-20261212-9c7ed1', `custom-20261212-${commit}0`,
    undefined, null, 123, '', 'main', 'v1.2',
    '01.2.3', 'v1.02.3', '1.2.03', 'v65536.0.0', '0.65536.0', '0.0.65536',
    '9007199254740993.0.0', 'v1.2.3-beta.1', '1.2.3+build.1',
    'v1.2.3\n', ' v1.2.3', 'v1.2.3/../../bad', 'v1.2.3;echo bad',
    `${release.tag}\nversion=9.9.9`,
  ]) {
    assert.throws(() => deriveReleaseVersion(tag, '7992', commit), /Release tag/, String(tag));
  }
});

test('source commits must be full lowercase SHA-1 values and match custom tag prefixes', () => {
  for (const source of [undefined, '9c7ed1f', commit.toUpperCase(), `${commit}\n`, 'g'.repeat(40)]) {
    assert.throws(() => deriveReleaseVersion(release.tag, '7992', source), /Source commit/);
  }
  assert.throws(() => deriveReleaseVersion(release.tag, '7992', 'a'.repeat(40)), /source commit/);
  assert.throws(() => deriveReleaseVersion(`custom-20261212-${commit.slice(0, -1)}0`, '7992', commit), /source commit/);
  assert.throws(() => deriveReleaseVersion('v1.2.3', '7992', '9c7ed1f'), /Source commit/);
});

test('both tag families require a canonical integer commit count from 1 through 65535', () => {
  for (const tag of [release.tag, 'v1.2.3']) {
    for (const count of [
      undefined, null, true, {}, 0, -1, 1.5, NaN, Infinity, 65536,
      Number.MAX_SAFE_INTEGER + 1, '', '01', '+1', '1e3', '7992 ', '7992\n',
    ]) {
      assert.throws(() => deriveReleaseVersion(tag, count, commit), /Commit count/, String(count));
    }
  }
});

test('the fork feed accepts only a bare safe ASCII owner/repository pair', () => {
  for (const repository of [release.repository, 'QuantumNous/new-api', 'owner_name/repo.name', 'Owner/.github']) {
    assert.equal(createReleaseConfig(pkg, { ...release, repository }).publish.url,
      `https://github.com/${repository}/releases/latest/download`);
  }
  for (const repository of [
    undefined, '', ' ', 'https://github.com/owner/repo', 'user:pass@owner/repo',
    'owner/repo/extra', '../repo', 'owner/..', '.../repo', 'owner/...',
    'owner/repo.', 'owner/../../repo', 'owner/%2e%2e', 'owner\\repo',
    'owner/repo?x=1', 'owner/repo#latest', 'owner/répo', ' owner/repo',
    'owner/repo\n', 'owner/repo\nversion=9.9.9', `${'o'.repeat(141)}/repo`,
  ]) {
    assert.throws(() => createReleaseConfig(pkg, { ...release, repository }), /Repository/, String(repository));
  }
});

test('release config preserves identity, all resources and licenses, target options and existing metadata without mutation', () => {
  const original = structuredClone(pkg);
  original.build.extraResources = [{ from: '../NOTICE', to: 'licenses/global-NOTICE' }];
  original.build.extraMetadata = {
    author: original.author,
    repository: structuredClone(original.repository),
    retained: { licenseFiles: ['LICENSE', 'NOTICE'] },
    version: '1.0.0',
    newApiReleaseTag: 'previous',
    newApiReleaseCommit: 'previous',
  };
  original.build.portable = { splashImage: 'icon.png' };
  original.build.linux.maintainer = 'Existing maintainer <maintainer@example.invalid>';
  const before = structuredClone(original);
  const config = createReleaseConfig(original, release);

  assert.deepEqual(original, before);
  assert.equal(config.appId, before.build.appId);
  assert.equal(config.productName, before.build.productName);
  assert.deepEqual(config.files, before.build.files);
  assert.deepEqual(config.directories, before.build.directories);
  assert.deepEqual(config.extraResources, before.build.extraResources);
  for (const platform of ['win', 'mac', 'linux', 'nsis', 'portable']) {
    const { artifactName, ...inherited } = config[platform];
    assert.equal(typeof artifactName, 'string');
    assert.deepEqual(inherited, before.build[platform], `${platform} options, entitlements and every license/resource survive`);
  }
  assert.deepEqual(config.extraMetadata, {
    ...before.build.extraMetadata,
    version: '2026.1212.7992',
    newApiReleaseTag: release.tag,
    newApiReleaseCommit: commit,
  });

  config.files.push('additional-file');
  config.mac.extraResources[0].to = 'another-path';
  config.extraMetadata.repository.url = 'https://example.invalid';
  assert.deepEqual(original, before, 'nested config objects must not alias the input package');
});

test('Debian release config supplies the fork maintainer without changing protected package attribution', () => {
  const before = structuredClone(pkg);
  const config = createReleaseConfig(pkg, release);
  assert.equal(config.linux.maintainer, 'azurekiln2333 <azurekiln2333@users.noreply.github.com>');
  assert.equal(config.productName, pkg.build.productName);
  assert.equal(pkg.author, 'QuantumNous');
  assert.deepEqual(pkg, before);

  const existing = structuredClone(pkg);
  existing.build.linux.maintainer = 'Existing maintainer <maintainer@example.invalid>';
  assert.equal(createReleaseConfig(existing, release).linux.maintainer, existing.build.linux.maintainer);
});

test('electron license files are installed and packaged from the electron dist for every platform', () => {
  // electron 42.x ships no postinstall of its own, so the root package must install
  // the binary dist; extraResources read LICENSE and LICENSES.chromium.html from it.
  assert.equal(pkg.scripts.postinstall, 'install-electron');
  for (const platform of ['mac', 'win', 'linux']) {
    const resources = pkg.build[platform].extraResources;
    for (const license of ['LICENSE', 'LICENSES.chromium.html']) {
      const entry = resources.find((resource) => resource.to === `licenses/electron/${license}`);
      assert.ok(entry, `${platform} packages ${license}`);
      assert.equal(entry.from, `node_modules/electron/dist/${license}`);
    }
  }
});

test('release config requires an electron-builder build object', () => {
  for (const invalid of [undefined, null, {}, { build: null }, { build: [] }, { build: 'config' }]) {
    assert.throws(() => createReleaseConfig(invalid, release), /build object/);
  }
});

test('the generic latest fork feed keeps the release tag and separates setup and portable assets', () => {
  const config = createReleaseConfig(pkg, release);
  assert.deepEqual(config.publish, {
    provider: 'generic',
    url: 'https://github.com/azurekiln2333/new-api/releases/latest/download',
    channel: 'latest',
  });
  assert.equal(config.detectUpdateChannel, false);
  assert.equal(config.artifactName, 'New-API-App-custom-20261212-9c7ed1f-${os}-${arch}.${ext}');
  assert.equal(config.win.artifactName, 'New-API-App-custom-20261212-9c7ed1f-windows-${arch}.${ext}');
  assert.equal(config.nsis.artifactName, 'New-API-App-custom-20261212-9c7ed1f-windows-${arch}-setup.${ext}');
  assert.equal(config.portable.artifactName, 'New-API-App-custom-20261212-9c7ed1f-windows-${arch}-portable.${ext}');
  assert.equal(config.linux.artifactName, 'New-API-App-custom-20261212-9c7ed1f-linux-${arch}.${ext}');
  assert.equal(config.mac.artifactName, 'New-API-App-custom-20261212-9c7ed1f-mac-${arch}.${ext}');
  const stable = createReleaseConfig(pkg, { ...release, tag: 'v1.2.3' });
  assert.equal(stable.extraMetadata.version, '1.2.3');
  assert.equal(stable.extraMetadata.newApiReleaseTag, 'v1.2.3');
  assert.equal(stable.nsis.artifactName, 'New-API-App-v1.2.3-windows-${arch}-setup.${ext}');
});

test('prepare CLI loads its adjacent package from any cwd and agrees with the exports and GitHub outputs', (t) => {
  const directory = mkdtempSync(path.join(tmpdir(), 'new-api-release-config-'));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  const output = path.join(directory, 'release config.json');
  const githubOutput = path.join(directory, 'github-output');
  writeFileSync(githubOutput, 'previous=value\n');
  const result = spawnSync(process.execPath, [helperPath, 'prepare', output], {
    cwd: directory,
    env: { ...releaseEnv, GITHUB_OUTPUT: githubOutput },
    encoding: 'utf8',
  });

  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stderr, '');
  assert.deepEqual(JSON.parse(readFileSync(output, 'utf8')), createReleaseConfig(pkg, release));
  assert.deepEqual(JSON.parse(result.stdout), {
    release_tag: release.tag,
    version: '2026.1212.7992',
    commit_count: 7992,
  });
  assert.equal(readFileSync(githubOutput, 'utf8'),
    'previous=value\nrelease_tag=custom-20261212-9c7ed1f\nversion=2026.1212.7992\ncommit_count=7992\n');
});

test('prepare rejects invalid arguments and release inputs before writing either output', (t) => {
  const directory = mkdtempSync(path.join(tmpdir(), 'new-api-release-invalid-'));
  t.after(() => rmSync(directory, { recursive: true, force: true }));
  const output = path.join(directory, 'config.json');
  const githubOutput = path.join(directory, 'github-output');
  writeFileSync(githubOutput, 'previous=value\n');
  for (const invalid of [
    { args: ['unknown', output] },
    { args: ['prepare'] },
    { args: ['prepare', output, 'extra'] },
    { env: { RELEASE_TAG: `${release.tag}\nversion=9.9.9` } },
    { env: { GITHUB_REPOSITORY: 'owner/../../repo' } },
    { env: { GITHUB_SHA: 'a'.repeat(40) } },
    { env: { COMMIT_COUNT: '65536' } },
  ]) {
    const result = spawnSync(process.execPath, [helperPath, ...(invalid.args || ['prepare', output])], {
      cwd: directory,
      env: { ...releaseEnv, ...invalid.env, GITHUB_OUTPUT: githubOutput },
      encoding: 'utf8',
    });
    assert.equal(result.status, 1, result.stderr);
    assert.equal(result.stdout, '');
    assert.equal(existsSync(output), false);
    assert.equal(readFileSync(githubOutput, 'utf8'), 'previous=value\n');
  }

  const previous = '{"preserve":"existing output"}\n';
  writeFileSync(output, previous);
  const result = spawnSync(process.execPath, [helperPath, 'prepare', output], {
    cwd: directory,
    env: { ...releaseEnv, RELEASE_TAG: `${release.tag}\nunsafe=1`, GITHUB_OUTPUT: githubOutput },
    encoding: 'utf8',
  });
  assert.equal(result.status, 1, result.stderr);
  assert.equal(readFileSync(output, 'utf8'), previous);
  assert.equal(readFileSync(githubOutput, 'utf8'), 'previous=value\n');
});
