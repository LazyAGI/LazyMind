import runpy
import sqlite3
import sys
import unittest
from contextlib import closing
from pathlib import Path


shape_hash = runpy.run_path(str(Path(__file__).with_name('generate-update-format.py')))['shape_hash']
# Canonical LF fingerprint, calculated before adding newline compatibility.
EXPECTED = '1eb1f2208f6d09cac355716a59ae4640b7ff1cc2eb80b92bcf248b9f7d73f7bc'
NON_CORE_LF = '941cd45fdbfa554730408d5c622f3b1e1c03b3458e9392519d319d18524d1b61'


def cases():
    layout = "CREATE TABLE sample ({e}-- a comment with a stray '{e}"
    layout += """[a] TEXT DEFAULT 'it''s\nquoted',{e}/* " comment{e}*/ """
    layout += '"name\nwith""quotes" TEXT, `back\ntick` INTEGER, [square\nname] INTEGER{e})'
    yield 'lf', layout.format(e='\n')
    mixed = layout.format(e='\r\n').replace('INTEGER\r\n)', 'INTEGER\n)')
    yield 'mixed', mixed
    yield 'changed-history', mixed
    for i, quoted in enumerate(("s\nquoted", 'name\nwith', 'back\ntick', 'square\nname')):
        yield f'changed-{i}', mixed.replace(quoted, quoted.replace('\n', '\r\n'))


def populate(db, ddl, name):
    db.executescript('''
        CREATE TABLE schema_migrations(version INTEGER, dirty INTEGER);
        INSERT INTO schema_migrations VALUES (1, 0);
        CREATE TABLE schema_migration_history(version INTEGER, name TEXT);
        INSERT INTO schema_migration_history VALUES (1, 'ini\ntial');
    ''')
    if name == 'changed-history':
        db.execute("UPDATE schema_migration_history SET name=?", ('ini\r\ntial',))
    db.execute(ddl)
    db.commit()


class CoreSchemaLineEndings(unittest.TestCase):
    def test_preserve_quoted_newlines(self):
        for name, ddl in cases():
            with self.subTest(name=name), closing(sqlite3.connect(':memory:')) as db:
                populate(db, ddl, name)
                self.assertEqual(shape_hash(db, core=False)[0] == NON_CORE_LF, name == 'lf')
                self.assertEqual(shape_hash(db, core=True)[0] == EXPECTED, not name.startswith('changed'))


if __name__ == '__main__':
    if len(sys.argv) == 3 and sys.argv[1] == '--fixtures':
        for name, ddl in cases():
            path = Path(sys.argv[2]) / (name + '.db')
            path.touch(exist_ok=False)
            with closing(sqlite3.connect(path)) as db:
                populate(db, ddl, name)
        print(EXPECTED, NON_CORE_LF)
    else:
        unittest.main()
