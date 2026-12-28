import importlib.util
from pathlib import Path
import unittest
import tempfile
import json

ROOT=Path(__file__).parent

def module(name):
    spec=importlib.util.spec_from_file_location(name,ROOT/(name+'.py'))
    obj=importlib.util.module_from_spec(spec);spec.loader.exec_module(obj);return obj

class OperationsContracts(unittest.TestCase):
    def test_identifier_escaping(self):
        backup=module('backup-postgres')
        self.assertEqual(backup.quote_ident('a"b'),'"a""b"')
        self.assertIn("'x''y'",backup.count_sql(["x'y"]))
    def test_non_root_and_readonly_release(self):
        deploy=module('activate-runtime')
        for service in ['atoman-backend','atoman-music-import-worker']:
            unit=deploy.unit_override('backend',service,Path('/opt/atoman/backend/releases/test'))
            for directive in ['User=atoman\n','NoNewPrivileges=true','ProtectHome=true','ProtectSystem=strict','CapabilityBoundingSet=','RUN_MIGRATIONS_ON_START=false','HTTP_HOST=127.0.0.1']:
                self.assertIn(directive,unit)
            self.assertNotIn('/root/',unit)
            self.assertNotIn('IOSchedulingClass=idle',unit)
        video_unit=deploy.unit_override('backend','atoman-video-worker',Path('/opt/atoman/backend/releases/test'))
        self.assertIn('Nice=10\n',video_unit)
        self.assertIn('IOSchedulingClass=idle\n',video_unit)
    def test_timeout_unwinds_cleanup_with_failure_status(self):
        with self.assertRaises(SystemExit) as raised:
            module('backup-postgres').terminate_on_signal(15, None)
        self.assertEqual(raised.exception.code,143)

    def test_managed_backend_mail_release_requires_complete_bundle(self):
        runtime=module('activate-runtime')
        with tempfile.TemporaryDirectory() as raw:
            path=Path(raw)
            for name in ('start_server','music_import_worker'):
                (path/name).write_bytes(b'fixture')
            # Old two-binary releases remain possible on hosts without mail.
            self.assertEqual(runtime.release_binary_names('backend',path,False),
                             ['start_server','music_import_worker'])
            with self.assertRaisesRegex(RuntimeError,'incomplete mail-enabled backend release'):
                runtime.release_binary_names('backend',path,True)
            for name in ('mail_outbox_worker','mail_maintenance_worker','mail_admin',
                         'mail_external_sync_worker','mail_followup_worker','newsletter_worker'):
                (path/name).write_bytes(b'fixture')
            names=runtime.release_binary_names('backend',path,True)
            self.assertEqual(len(names),8)
            (path/'mail_followup_worker').unlink()
            with self.assertRaisesRegex(RuntimeError,'mail_followup_worker'):
                runtime.release_binary_names('backend',path,True)
            (path/'mail_followup_worker').write_bytes(b'fixture')
            (path/'newsletter_worker').unlink()
            with self.assertRaisesRegex(RuntimeError,'newsletter_worker'):
                runtime.release_binary_names('backend',path,True)

    def test_managed_environment_overrides_unsafe_old_paths(self):
        text=module('activate-runtime').managed_backend_environment('LOG_DIR=/root/old\nHTTP_HOST=0.0.0.0\nRUN_MIGRATIONS_ON_START=true')
        env=dict(line.split('=',1) for line in text.splitlines())
        self.assertEqual(env['HTTP_HOST'],'127.0.0.1')
        self.assertEqual(env['RUN_MIGRATIONS_ON_START'],'false')
        self.assertEqual(env['LOG_DIR'],'/var/log/atoman')

    def test_retention_only_removes_own_completed_backups(self):
        backup=module('backup-postgres')
        with tempfile.TemporaryDirectory() as raw:
            root=Path(raw)
            for name in ['20260101','20260102','20260103']:
                directory=root/name; directory.mkdir()
                (directory/'COMPLETE').touch()
                (directory/'manifest.json').write_text(json.dumps({'format':'atoman-postgres-logical-v1','complete':True}))
            for name in ['unrelated','partial']:
                (root/name).mkdir()
            (root/'symlink').symlink_to(root/'20260103',target_is_directory=True)
            backup.prune_managed_backups(root,2)
            self.assertFalse((root/'20260101').exists())
            for name in ['20260102','20260103','unrelated','partial','symlink']:
                self.assertTrue((root/name).exists())

    def test_release_retention_protects_current_rollbacks_and_unrelated(self):
        runtime=module('activate-runtime')
        import os
        with tempfile.TemporaryDirectory() as raw:
            root=Path(raw)
            releases=root/'releases'; releases.mkdir()
            backups=root/'backups'; backups.mkdir()
            names=['r1-old','r2-rollback','r3-mid','r4-new','r5-newest']
            for idx,name in enumerate(names):
                d=releases/name; d.mkdir()
                (d/'manifest.json').write_text('{}')
                ts=1700000000+idx*100
                os.utime(d,(ts,ts))
            unrelated=releases/'manual-dir'; unrelated.mkdir()
            symlink=releases/'r-link'; symlink.symlink_to(releases/'r5-newest',target_is_directory=True)
            current=root/'current'; current.symlink_to(releases/'r5-newest',target_is_directory=True)
            rb=backups/'runtime-backend-20261223T000000Z'; rb.mkdir()
            (rb/'overrides.json').write_text('/opt/atoman/backend/releases/r2-rollback/start_server')
            protected=runtime.protected_release_names('backend',current,backups_root=backups,max_backups=2)
            removed=runtime.prune_managed_releases(releases,keep_count=2,protected_names=protected)
            self.assertEqual(removed,['r3-mid','r1-old'])
            for kept in ['r2-rollback','r4-new','r5-newest','manual-dir','r-link']:
                self.assertTrue((releases/kept).exists())

    def test_mirror_credential_and_loopback(self):
        unit=module('activate-runtime').unit_override('mirror','atoman-mirror',Path('/opt/atoman/mirror/releases/test'))
        self.assertIn('LoadCredential=mirror-config:',unit)
        self.assertIn('SERVER_HOST=127.0.0.1',unit)
        self.assertIn('User=atoman-mirror',unit)

if __name__=='__main__':unittest.main()
