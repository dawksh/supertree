#!/usr/bin/env bash
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
python3 - "$ROOT" <<'PY'
import json, os, pathlib, shutil, subprocess, sys, tempfile
root = pathlib.Path(sys.argv[1])
with tempfile.TemporaryDirectory() as d:
    p = pathlib.Path(d); repo = p/'repo'; repo.mkdir(); tools = p/'tools'; tools.mkdir()
    def run(*args, env=None):
        r = subprocess.run(args, cwd=repo, env=env, text=True, capture_output=True)
        assert r.returncode == 0, (args, r.stdout, r.stderr)
        return r.stdout.strip()
    def git(*args): return run('git', *args)
    git('init', '-q', '-b', 'main')
    git('config', 'user.email', 'test@example.invalid'); git('config', 'user.name', 'Test')
    (repo/'scripts').mkdir(); (repo/'.github/workflows').mkdir(parents=True)
    shutil.copy(root/'scripts/release.sh', repo/'scripts/release.sh')
    shutil.copy(root/'scripts/package-release.sh', repo/'scripts/package-release.sh')
    shutil.copy(root/'scripts/check-go-vulnerabilities.sh', repo/'scripts/check-go-vulnerabilities.sh')
    (repo/'bin/st-lib').mkdir(parents=True); (repo/'tmux').mkdir()
    (repo/'bin/st').write_text("ST_VERSION='dev'\n")
    (repo/'bin/st-lib/core.sh').write_text('true\n')
    (repo/'scripts/legacy-upgrade.sh').write_text("ST_VERSION='dev'\n")
    (repo/'install.sh').write_text('true\n')
    (repo/'tmux/supertree.conf').write_text('config\n')
    (repo/'.github/workflows/release.yml').write_text('workflow\n')
    git('add', '.'); git('commit', '-qm', 'base'); git('tag', 'v1.0.0')
    git('remote', 'add', 'origin', str(repo))
    state = p/'state.json'; state.write_text(json.dumps({'latest':'v1.0.0', 'labels':{}, 'published':[], 'canary':[]}))
    gh = tools/'gh'
    gh.write_text('''#!/usr/bin/env python3
import json, os, pathlib, subprocess, sys
p=os.environ['STATE']; s=json.load(open(p)); a=[x for x in sys.argv[1:] if x!='--paginate']
def save(): json.dump(s,open(p,'w'))
if a[0]=='api':
 if a[1].endswith('/releases/latest'): print(s['latest'])
 elif a[1].endswith('/releases'): print('\\n'.join(['v1.0.0']+[t for t,_ in s['published']]))
 else:
  sha=a[1].split('/')[-2]; print('\\n'.join(s['labels'].get(sha,[])))
elif a[:2]==['release','view']:
 tag=a[2]
 if tag not in [t for t,_ in s['published']]: sys.exit(1)
 print('false', 'true' if tag in s['canary'] else 'false')
elif a[:2]==['release','create']:
 subprocess.check_call(['git','tag',a[2],a[a.index('--target')+1]])
elif a[:2]==['release','download']:
 target=pathlib.Path(a[a.index('--dir')+1])
 for platform in ['darwin-amd64','darwin-arm64','linux-amd64','linux-arm64']:
  (target / ('st-next-' + platform)).write_text(platform)
elif a[:2]==['release','edit']:
 tag=a[2]
 if '--draft=false' in a:
  s['published'].append([tag,subprocess.check_output(['git','rev-parse',tag],text=True).strip()])
 if '--prerelease' in a:
  s['canary'].append(tag)
 if '--prerelease=false' in a and tag in s['canary']: s['canary'].remove(tag)
 if '--latest' in a: s['latest']=tag
 save()
'''); gh.chmod(0o755)
    env = dict(os.environ, PATH=str(tools)+os.pathsep+os.environ['PATH'], STATE=str(state), GITHUB_REPOSITORY='test/repo')
    def commit(labels, fail=False):
        marker=repo/'fail-check'
        if fail: marker.write_text('fail')
        elif marker.exists(): marker.unlink()
        git('add', '-A'); git('commit','-q','--allow-empty','-m','merge'); sha=git('rev-parse','HEAD')
        data=json.loads(state.read_text()); data['labels'][sha]=labels; state.write_text(json.dumps(data)); return sha
    def release(*args):
        return run('bash','-c', 'source scripts/release.sh; check_source() { [[ ! -f $1/fail-check ]]; }; main "$@"', 'release', *args, env=env)
    def promote_fails(tag):
        r = subprocess.run(['bash','scripts/release.sh','promote',tag], cwd=repo, env=env, text=True, capture_output=True)
        return r.returncode != 0
    def published(): return json.loads(state.read_text())['published']
    def channels():
        s = json.loads(state.read_text()); return s['latest'], s['canary']
    skipped=commit(['release:skip','release:major']); release()
    assert published()==[], ('skipped tip was released', published())
    release(); assert published()==[], ('retry released skipped tip', published())
    following=commit([]); release()
    assert published()==[['v2.0.0',following]], ('deferred major bump missing', published())
    commit(['release:skip','release:minor'])
    commit(['release:skip'], fail=True)
    commit(['release:major'], fail=True)
    after=commit([])
    trailing=commit(['release:skip','release:minor'])
    release()
    assert published()==[['v2.0.0',following], ['v3.0.0',after]], ('backlog handling', published())
    release()
    assert len(published()) == 2, ('trailing skip released on retry', published())
    final=commit([]); release()
    assert published()[-1]==['v3.1.0',final], ('trailing minor lost', published())
    extra=commit([]); release()
    assert published()[-1]==['v3.1.1',extra], ('skip or bump leaked', published())
    assert channels()==('v3.1.1', []), ('stable releases marked canary', channels())

    canary=commit(['release:canary','release:minor']); release()
    assert published()[-1]==['v3.2.0',canary] and channels()==('v3.1.1',['v3.2.0']), ('canary label', channels())
    unlabeled=commit([]); release()
    assert published()[-1]==['v3.2.1',unlabeled] and channels()==('v3.1.1',['v3.2.0','v3.2.1']), ('canary period ended early', channels())
    assert promote_fails('v3.1.1'), 'promoted a stable release'
    assert promote_fails('v9.9.9'), 'promoted a missing release'
    release('promote','v3.2.0')
    assert channels()==('v3.2.0',['v3.2.1']), ('promotion', channels())
    assert published()[-1]==['v3.2.1',unlabeled], ('promotion rebuilt a release', published())
    still=commit([]); release()
    assert published()[-1]==['v3.2.2',still] and channels()==('v3.2.0',['v3.2.1','v3.2.2']), ('newer canary ignored', channels())
    release('promote','v3.2.2')
    assert promote_fails('v3.2.1'), 'promoted a canary older than stable'
    back=commit([]); release()
    assert published()[-1]==['v3.2.3',back] and channels()==('v3.2.3',['v3.2.1']), ('stable after promotion', channels())
    commit(['release:skip','release:canary'])
    carried=commit([]); release()
    assert published()[-1]==['v3.2.4',carried] and 'v3.2.4' in channels()[1], ('skipped canary label lost', channels())

    # Keep the release checks offline while driving the actual packaging,
    # scanner invocations and publication decisions.
    (repo/'go.mod').write_text('module example.test/release\n')
    go = tools/'go'
    go.write_text('''#!/usr/bin/env python3
import os, pathlib, sys
assert 'GH_TOKEN' not in os.environ
args = sys.argv[1:]
if args == ['version']:
    print('fixture go toolchain')
else:
    out = pathlib.Path(args[args.index('-o') + 1])
    out.write_text(os.environ['GOOS'] + '-' + os.environ['GOARCH'])
''')
    go.chmod(0o755)
    scanner = tools/'govulncheck'
    scanner.write_text('''#!/usr/bin/env python3
import os, pathlib, sys
assert 'GH_TOKEN' not in os.environ
args = sys.argv[1:]
entry = 'source' if args == ['./...'] else pathlib.Path(args[-1]).name
with open(os.environ['SCAN_LOG'], 'a') as log:
    print(entry, file=log)
sys.exit(entry == os.environ.get('FAIL_SCAN'))
''')
    scanner.chmod(0o755)
    scan_log = p/'scans'
    env.update(GH_TOKEN='fixture', SCAN_LOG=str(scan_log), FAIL_SCAN='st-next-linux-arm64')
    candidate = commit(['release:canary'])
    def release_with_failed_scan():
        return subprocess.run(
            ['bash', '-c', 'source scripts/release.sh; check_source() { :; }; main', 'release'],
            cwd=repo, env=env, text=True, capture_output=True,
        )
    denied = release_with_failed_scan()
    assert denied.returncode != 0, (denied.stdout, denied.stderr)
    assert published()[-1][1] != candidate, 'release published after a failed binary scan'
    expected = ['source', 'st-next-darwin-amd64', 'st-next-darwin-arm64', 'st-next-linux-amd64', 'st-next-linux-arm64']
    assert scan_log.read_text().splitlines() == expected
    env['FAIL_SCAN'] = 'source'
    scan_log.unlink()
    denied = release_with_failed_scan()
    assert denied.returncode != 0 and scan_log.read_text().splitlines() == ['source']
    assert published()[-1][1] != candidate, 'release published after a failed source scan'
    env.pop('FAIL_SCAN')
    scan_log.unlink()
    release()
    assert published()[-1][1] == candidate and scan_log.read_text().splitlines() == expected
    candidate_tag = published()[-1][0]
    env['FAIL_SCAN'] = 'st-next-linux-arm64'
    scan_log.unlink()
    assert promote_fails(candidate_tag), 'promoted a canary that failed the binary scan'
    assert candidate_tag in channels()[1] and scan_log.read_text().splitlines() == expected[1:]
    env.pop('FAIL_SCAN')
    scan_log.unlink()
    release('promote', candidate_tag)
    assert channels()[0] == candidate_tag and scan_log.read_text().splitlines() == expected[1:]
    print('ok: source and binary scan failures stop release publication and promotion')
    print('ok: skip tip, retries, repeated skips, backlog, failed checks, deferred bumps, canaries, and promotion')
PY
