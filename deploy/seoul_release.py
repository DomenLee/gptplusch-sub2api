#!/usr/bin/env python3
"""Root-owned Seoul release service. Only the main app may be recreated."""
import datetime
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import signal
import subprocess
import sys
import time
import urllib.request

sys.path.insert(0, str(Path(__file__).resolve().parent))
from vultr_rollout import (IMAGE, REPO, RolloutError, atomic, github, inspect,
                           json_command, migration_tree, run, validate_target)

ROOT = Path('/opt/sub2api-seoul')
CONFIG = ROOT / 'compose.json'
APP = 'seoul-sub2api'
PROJECT = 'sub2api-seoul'
DB = 'seoul-postgres'
EDGE = 'seoul-test-edge'
COMPOSE = ['docker', 'compose', '-p', PROJECT, '--project-directory', str(ROOT), '-f', str(CONFIG)]


def require(ok, message):
    if not ok:
        raise RolloutError(message)


def check_main(sha):
    require(github('git/ref/heads/main')['object']['sha'] == sha, 'Not the current main commit')


def version_at(sha):
    url = f'https://raw.githubusercontent.com/{REPO}/{sha}/backend/cmd/server/VERSION'
    with urllib.request.urlopen(url, timeout=20) as response:
        version = response.read(128).decode().strip()
    require(re.fullmatch(r'(0|[1-9]\d*)(\.(0|[1-9]\d*)){2}', version), 'Unstable VERSION')
    return version


def image_info(sha, digest=None):
    image = IMAGE + sha
    validate_target(sha, image)
    meta = json_command('docker', 'image', 'inspect', image)[0]
    labels = meta['Config']['Labels']
    version = version_at(sha)
    require(labels.get('org.opencontainers.image.revision') == sha and
            labels.get('org.opencontainers.image.source') == 'https://github.com/' + REPO and
            labels.get('org.opencontainers.image.version') == version, 'Image metadata mismatch')
    if digest:
        require(IMAGE[:-1] + '@sha256:' + digest in meta['RepoDigests'], 'Build digest mismatch')
    return meta['Id'], version


def dependencies():
    result = {}
    for name in (DB, 'seoul-redis', EDGE):
        info = inspect(name)
        state = info['State']
        require(state['Running'] and (name == EDGE or state['Health']['Status'] == 'healthy'),
                'Unhealthy: ' + name)
        result[name] = (info['Id'], state['StartedAt'])
    return result


def verify(sha, image_id, version, deps):
    for _ in range(60):
        info = inspect(APP)
        state = info['State']
        require(state['Running'] and info['Image'] == image_id and info['Config']['Image'] == IMAGE + sha,
                'Unexpected runtime image or state')
        if state['Health']['Status'] == 'healthy':
            break
        time.sleep(3)
    else:
        raise RolloutError('Readiness timeout')
    result = run(['docker', 'exec', APP, '/app/sub2api', '-version'])
    require(f'Sub2API {version} (commit: {sha},' in result.stdout + result.stderr, 'Binary mismatch')
    run(['docker', 'exec', APP, 'wget', '-q', '-T', '8', '-O', '/dev/null', 'http://127.0.0.1:8080/health'])
    edge = run(['curl', '--noproxy', '*', '-fsS', '--max-time', '8', '--retry', '3', '--resolve',
                'ai.gptplusch.store:443:127.0.0.1', '-o', '/dev/null', '-w', '%{http_code}',
                'https://ai.gptplusch.store/health'])
    require(edge.stdout == '200' and dependencies() == deps, 'Edge or dependency check failed')
    print(f'healthy version={version} commit={sha} image={image_id}', flush=True)


def backup(folder, original, info, deps):
    env = dict(pair.split('=', 1) for pair in info['Config']['Env'])
    user, db = env['DATABASE_USER'], env['DATABASE_DBNAME']
    require(env['DATABASE_HOST'] in ('postgres', DB) and
            all(re.fullmatch('[a-zA-Z0-9_]+', field) for field in (user, db)), 'Unexpected DB')
    folder.mkdir(mode=0o700, parents=True)
    atomic(folder / 'compose.json', original)
    atomic(folder / 'before.json', json.dumps({'image': info['Config']['Image'], 'id': info['Image'],
                                               'container': info['Id'], 'dependencies': deps}))
    size = run(['docker', 'exec', DB, 'psql', '-XAt', '-U', user, '-d', db, '-c',
                'SELECT pg_database_size(current_database())']).stdout
    require(shutil.disk_usage(folder).free > int(size) + 2**31, 'Insufficient backup space')
    partial = folder / 'database.dump.partial'
    with partial.open('xb') as output:
        subprocess.run(['docker', 'exec', DB, 'pg_dump', '-U', user, '-d', db, '-Fc', '-Z1'],
                       stdout=output, stderr=subprocess.PIPE, timeout=480, check=True)
    with partial.open('rb') as data:
        subprocess.run(['docker', 'exec', '-i', DB, 'pg_restore', '--list'], stdin=data,
                       stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, timeout=90, check=True)
    partial.rename(folder / 'database.dump')
    checksums = []
    for file in sorted(folder.iterdir()):
        with file.open('rb') as data:
            checksums.append(hashlib.file_digest(data, 'sha256').hexdigest() + '  ' + file.name + '\n')
    atomic(folder / 'SHA256SUMS', ''.join(checksums))
    run(['sh', '-c', 'cd "$1" && sha256sum -c SHA256SUMS', 'verify', str(folder)])
    print('backup=' + str(folder), flush=True)


def recreate(config):
    atomic(CONFIG, config)
    run(COMPOSE + ['up', '-d', '--no-deps', '--no-build', '--pull', 'never', '--force-recreate',
                   'sub2api'], timeout=240)


def logs(folder, name):
    log = run(['docker', 'logs', '--tail', '2000', APP], check=False, timeout=20)
    atomic(folder / name, log.stdout + log.stderr)
    return log


def switch(folder, original, candidate, previous, target, deps):
    require(CONFIG.read_text() == original, 'Compose changed during backup')
    atomic(folder / 'status', 'applying\n')
    try:
        recreate(candidate)
        verify(*target, deps)
        log = logs(folder, 'startup.log')
        require(not log.returncode and not re.search(r'"level":"fatal"|panic:|migration.*(fail|error)|failed.*migration',
                                                     log.stdout + log.stderr, re.I), 'Startup failed')
        atomic(folder / 'status', 'complete\n')
    except BaseException:
        try:
            logs(folder, 'failure.log')
        finally:
            require(CONFIG.read_text() in (original, candidate), 'Concurrent edits: manual review required')
            recreate(original)
            verify(*previous, deps)
            atomic(folder / 'status', 'rolled-back\n')
        raise


def deploy(instance):
    require(re.fullmatch('[0-9a-f]{40}-[0-9a-f]{64}', instance), 'Invalid release request')
    sha, digest = instance.split('-')
    check_main(sha)
    original = CONFIG.read_text()
    config = json.loads(original)
    app = config['services']['sub2api']
    current = inspect(APP)
    labels = current['Config']['Labels']
    require(app['container_name'] == APP and current['Config']['Image'] == app['image'] and
            labels['com.docker.compose.project'] == PROJECT and labels['com.docker.compose.service'] == 'sub2api'
            and labels['com.docker.compose.project.config_files'] == str(CONFIG), 'Wrong Compose target')
    old = app['image'].removeprefix(IMAGE)
    validate_target(old, app['image'])
    deps = dependencies()
    previous = (old, *image_info(old))
    verify(*previous, deps)
    if sha == old:
        image_info(sha, digest)
        return
    require(migration_tree(old) == migration_tree(sha), 'Schema change requires separate review')
    run(['docker', 'pull', IMAGE + sha], timeout=300)
    target = (sha, *image_info(sha, digest))
    app['image'] = IMAGE + sha
    candidate = json.dumps(config, ensure_ascii=False, indent=2) + '\n'
    stamp = datetime.datetime.now(datetime.timezone.utc).strftime('%Y%m%dT%H%M%SZ')
    folder = ROOT / 'release-backups' / (stamp + '-' + sha[:12])
    backup(folder, original, current, deps)
    atomic(folder / 'candidate.json', candidate)
    run(COMPOSE[:-1] + [str(folder / 'candidate.json'), 'config', '-q'])
    check_main(sha)
    require(inspect(APP)['Id'] == current['Id'] and deps == dependencies(), 'Deployment drift')
    for ref, image_id, _ in (previous, target):
        require(json_command('docker', 'image', 'inspect', IMAGE + ref)[0]['Id'] == image_id, 'Tag changed')
    switch(folder, original, candidate, previous, target, deps)


def interrupted(*_):
    raise RolloutError('Interrupted')


if __name__ == '__main__':
    os.umask(0o077)
    signal.signal(signal.SIGTERM, interrupted)
    try:
        require(os.geteuid() == 0 and len(sys.argv) == 2, 'Expected root and release ID')
        with (ROOT / '.release.lock').open('a') as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            deploy(sys.argv[1])
    except Exception as error:
        # Do not leak expanded Compose or database diagnostics to CI or the journal.
        print('Release failed:', str(error) if isinstance(error, RolloutError) else type(error).__name__,
              file=sys.stderr)
        sys.exit(1)
