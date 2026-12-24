from pathlib import Path
from contextlib import closing, contextmanager
import runpy
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch


ROOT = Path(__file__).resolve().parents[2]
FIXTURES = ROOT / 'local/local-runtime-manager/testdata/update-format'
OWNER = runpy.run_path(str(FIXTURES / 'producer.py'))


class UpdateFormatLazyLLMLifecycleTest(unittest.TestCase):
    def test_complete_service_initializes_processor_store(self):
        with tempfile.TemporaryDirectory(prefix='lazymind-service-format-') as directory:
            filename = Path(directory) / 'lazyllm.db'
            subprocess.run([sys.executable, '-I', '-B', str(FIXTURES / 'lazyllm_lifecycle.py'),
                            str(ROOT), str(filename)], check=True, capture_output=True,
                           text=True, timeout=60)
            with closing(sqlite3.connect(filename)) as db:
                db.execute("SELECT 1 FROM lazyllm_algorithm LIMIT 0")


@contextmanager
def retained_connections():
    connect = sqlite3.connect
    connections = []

    def retain(*args, **kwargs):
        db = connect(*args, **kwargs)
        connections.append(db)
        return db

    with patch.object(sqlite3, 'connect', side_effect=retain):
        try:
            yield connections
        finally:
            for db in connections:
                db.close()


class UpdateFormatSQLiteConnectionTest(unittest.TestCase):
    def assert_connections_closed(self, connections):
        self.assertTrue(connections)
        for db in connections:
            with self.assertRaises(sqlite3.ProgrammingError):
                db.execute('SELECT 1')

    def test_snapshot_closes_connections_on_success_and_error(self):
        for family in ('segments', 'core'):
            with self.subTest(family=family), tempfile.TemporaryDirectory() as directory:
                filename = Path(directory) / 'snapshot.db'
                with closing(sqlite3.connect(filename)) as db, db:
                    db.execute('CREATE TABLE sample (id INTEGER)')
                with retained_connections() as connections:
                    if family == 'core':
                        with self.assertRaisesRegex(sqlite3.OperationalError, 'no such table: schema_migrations'):
                            OWNER['snapshot'](filename, family)
                    else:
                        shape = OWNER['snapshot'](filename, family)
                        self.assertEqual(shape['schema'][0]['name'], 'sample')
                    self.assert_connections_closed(connections)


if __name__ == '__main__':
    unittest.main()
