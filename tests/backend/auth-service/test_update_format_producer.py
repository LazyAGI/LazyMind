from contextlib import closing
import json
import os
from pathlib import Path
import runpy
import sqlite3
import subprocess
import sys
import tempfile
import unittest


ROOT = Path(__file__).resolve().parents[3]
PRODUCER = runpy.run_path(str(ROOT / 'local/local-runtime-manager/testdata/update-format/producer.py'))


class UpdateFormatAuthOwnerTest(unittest.TestCase):
    def test_auth_schema_matches_captured_owner(self):
        PRODUCER['check_fixture'](ROOT, 'auth')

    def test_installed_auth_startup_migrates_existing_roles_to_target_format(self):
        with tempfile.TemporaryDirectory() as temp:
            database = Path(temp) / 'auth.db'
            env = dict(os.environ, LAZYMIND_DATABASE_URL='sqlite:///' + database.as_posix(),
                       LAZYMIND_STATE_BACKEND='sqlite', LAZYMIND_STATE_SQLITE_PATH=str(Path(temp) / 'state.db'))
            subprocess.run([sys.executable, '-I', '-B', str(Path(__file__).resolve()), '--upgrade-fixture'],
                           env=env, cwd=ROOT / 'backend/auth-service', check=True, timeout=30)
            with closing(sqlite3.connect(database.as_uri() + '?mode=ro', uri=True)) as db:
                self.assertEqual(db.execute("SELECT name FROM roles WHERE id=?", (ROLE_ID,)).fetchone(), ('stored-role',))
                self.assertEqual(db.execute("SELECT count(*) FROM github_star_intents").fetchone(), (0,))
                digest, _ = runpy.run_path(str(ROOT / 'desktop/scripts/generate-update-format.py'))['shape_hash'](db)
            recipe = json.loads((ROOT / 'local/local-runtime-manager/update-format-v2.json').read_text())
            self.assertEqual(digest, recipe['families']['auth'])

    def test_auth_state_schema_matches_captured_owner(self):
        PRODUCER['check_fixture'](ROOT, 'auth-state')


ROLE_ID = '0123456789abcdef0123456789abcdef'


def upgrade_fixture():
    from alembic import command
    from alembic.config import Config
    sys.path.insert(0, str(ROOT / 'backend/auth-service'))
    from api.auth import on_startup

    config = Config('alembic.ini')
    command.upgrade(config, 'b7c8d9e0f1a2')
    with closing(sqlite3.connect(os.environ['LAZYMIND_DATABASE_URL'].removeprefix('sqlite:///'))) as db, db:
        db.execute("INSERT INTO roles (id,name,built_in) VALUES (?, 'stored-role', 0)", (ROLE_ID,))
    on_startup()


if __name__ == '__main__':
    if sys.argv[1:] == ['--upgrade-fixture']:
        upgrade_fixture()
    else:
        unittest.main()
