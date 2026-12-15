import hashlib
import json
import re
import subprocess
from pathlib import Path

root = Path.cwd()
evidence = root / 'bin/r33-validation/ci-48664333828'
allowed = set((evidence / 'pr91-paths.txt').read_text(encoding='utf-8-sig').splitlines())
verified = []
for directory in ['go-format', 'frontend-format']:
    patch = evidence / directory / 'format.patch'
    lines = patch.read_text(encoding='utf-8').splitlines()
    index = 0
    while index < len(lines):
        if not lines[index].startswith('--- '):
            index += 1
            continue
        target = lines[index + 1][4:]
        if target.startswith('b/'):
            target = target[2:]
        if target not in allowed:
            raise SystemExit(f'out-of-PR path: {target}')
        source = subprocess.check_output(['git', 'show', f'HEAD:{target}']).decode('utf-8').splitlines()
        expected = []
        consumed = 0
        index += 2
        while index < len(lines) and lines[index].startswith('@@'):
            match = re.match(r'@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@', lines[index])
            if not match:
                raise SystemExit('invalid hunk')
            start = int(match.group(1)) - 1
            expected.extend(source[consumed:start])
            consumed = start
            index += 1
            while index < len(lines) and not lines[index].startswith(('@@', 'diff ', '--- ')):
                line = lines[index]
                if line.startswith((' ', '-')):
                    if consumed >= len(source) or source[consumed] != line[1:]:
                        raise SystemExit(f'source mismatch: {target}:{consumed + 1}')
                    consumed += 1
                if line.startswith((' ', '+')):
                    expected.append(line[1:])
                index += 1
        expected.extend(source[consumed:])
        actual = (root / target).read_text(encoding='utf-8').splitlines()
        if actual != expected:
            raise SystemExit(f'output differs from hosted patch: {target}')
        verified.append(target)
print(f'exact_hosted_patch_outputs={len(verified)}; out_of_scope_paths=0; source_mismatches=0; output_mismatches=0')
for target in verified:
    print(f'{target}\t{hashlib.sha256((root / target).read_bytes()).hexdigest().upper()}')
inventory = [{'path': path, 'sha256': hashlib.sha256((root / path).read_bytes()).hexdigest().upper()}
             for path in sorted(allowed)]
(evidence / 'pr91-current-paths-sha256.json').write_text(json.dumps(inventory, indent=2) + '\n', encoding='utf-8')
print(f'complete_pr_paths={len(inventory)}')
