import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import Mock, patch

DEPLOY = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(DEPLOY))
import seoul_release as m

SHA, OLD, DIGEST = 'a' * 40, 'b' * 40, 'c' * 64
INSTANCE = SHA + '-' + DIGEST


class SeoulReleaseTests(unittest.TestCase):
    def test_workflow(self):
        text = (DEPLOY.parent / '.github/workflows/docker-image.yml').read_text()
        for required in ('environment: seoul-production', 'secrets.SEOUL_SSH_PRIVATE_KEY',
                         'StrictHostKeyChecking=yes', '43.166.9.150', 'needs.build.outputs.digest',
                         '"deploy ${TARGET_SHA} ${TARGET_DIGEST}"'):
            self.assertIn(required, text)
        self.assertNotIn('VULTR_', text)
        self.assertIn("if: github.ref == 'refs/heads/main'", text.split('\n  deploy:')[1])

    def test_forced_command(self):
        for command in ('', 'deploy ' + SHA, 'deploy main sha256:' + DIGEST,
                        'deploy ' + SHA + ' sha256:' + DIGEST + ' extra'):
            result = subprocess.run(['/bin/bash', DEPLOY / 'seoul-ssh-command.sh'], capture_output=True,
                                    env=dict(os.environ, SSH_ORIGINAL_COMMAND=command))
            self.assertEqual(result.returncode, 64)

    def test_invalid_or_stale(self):
        with patch.object(m, 'github', return_value={'object': {'sha': OLD}}), patch.object(m, 'run') as run:
            for value in ('main', SHA, INSTANCE + 'x', INSTANCE):
                with self.assertRaises(m.RolloutError):
                    m.deploy(value)
            run.assert_not_called()

    def test_digest(self):
        labels = {'org.opencontainers.image.' + k: v for k, v in
                  [('source', 'https://github.com/' + m.REPO), ('version', '0.2.30'), ('revision', SHA)]}
        meta = {'Id': 'id', 'Config': {'Labels': labels}, 'RepoDigests': [m.IMAGE[:-1] + '@sha256:' + DIGEST]}
        with patch.object(m, 'json_command', return_value=[meta]), patch.object(m, 'version_at', return_value='0.2.30'):
            self.assertEqual(m.image_info(SHA, DIGEST), ('id', '0.2.30'))
            with self.assertRaises(m.RolloutError):
                m.image_info(SHA, 'd' * 64)

    def test_only_main_application(self):
        with patch.object(m, 'run') as run, patch.object(m, 'atomic'):
            m.recreate('config')
            command = run.call_args.args[0]
            self.assertEqual(command[-1], 'sub2api')
            self.assertIn('--no-deps', command)
            self.assertIn('--no-build', command)
            self.assertNotIn('down', command)

    def test_switch(self):
        for outcome in ('ok', 'readiness', 'panic', 'drift'):
            with self.subTest(outcome=outcome), tempfile.TemporaryDirectory() as directory:
                folder = Path(directory)
                config = folder / 'compose.json'
                config.write_text('other' if outcome == 'drift' else 'old')
                log = Mock(stdout='panic: fail' if outcome == 'panic' else 'started', stderr='', returncode=0)
                with patch.object(m, 'CONFIG', config), patch.object(m, 'run', return_value=log) as run, \
                        patch.object(m, 'verify') as verify:
                    if outcome == 'readiness':
                        verify.side_effect = [m.RolloutError('unhealthy'), None]
                    args = (folder, 'old', 'new', (OLD, 'prev', '1'), (SHA, 'next', '2'), {})
                    if outcome == 'ok':
                        m.switch(*args)
                        self.assertEqual(config.read_text(), 'new')
                        self.assertEqual((folder / 'status').read_text(), 'complete\n')
                    else:
                        with self.assertRaises(m.RolloutError):
                            m.switch(*args)
                        if outcome == 'drift':
                            run.assert_not_called()
                            self.assertEqual(config.read_text(), 'other')
                            continue
                        self.assertEqual(config.read_text(), 'old')
                        self.assertEqual((folder / 'status').read_text(), 'rolled-back\n')
                        verify.assert_called_with(OLD, 'prev', '1', {})
                        self.assertTrue((folder / 'failure.log').is_file())
                    self.assertNotIn('pg_restore', str(run.call_args_list))
