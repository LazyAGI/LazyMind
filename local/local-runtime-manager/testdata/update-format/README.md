# Update-format fixtures

These schema-only captures come from isolated databases created by the actual owners at source commit `70b5b4835c4e01fce60e87b91ba86b613893df41` and LazyLLM `d53007dd95ce5f9180399a095cf81fb0b643093a`. They contain schema metadata only.

The Runtime Manager tests build the Core fixture producer and run the real migrations and `episode.Initialize` once per test process. Each test gets a separate copy of the closed SQLite database. The first test that needs the fixture logs the producer's build and database generation durations. To see them, run `go test -count=1 -v -run '^TestUpdateFormatV2' .` from `local/local-runtime-manager`.

| Family | Actual producer |
| --- | --- |
| core | `migrate.NewRunner("sqlite", tempDB, "migrations").Up(0)` then `episode.Initialize` |
| core-state | `state.NewSQLiteStore` |
| scan | `SQLRepository.AutoMigrate` |
| scan-state | Scan `state.NewSQLiteStore` |
| auth | Auth Alembic `upgrade head` against a temporary SQLite URL |
| auth-state | Auth `SQLiteStateStore` |
| channel | `SQLiteGatewayStore.initialize` |
| lazyllm | Pinned `DocManager` with only parser health transport stubbed; real SQL/migrations/indexes |
| segments | Pinned `SQLiteStore.connect`, before collections exist |

`producer.py` recreates the Python-owned fixtures in a caller-provided temporary path. Segment operations execute the pinned class AST unchanged, neutralizing only the framework base/import/decorator boundary; SQLite, DDL and serialization remain real. `snapshot` captures SQLite schema objects and Core migration metadata. Do not capture application row contents.

The owner tests check that each service initializes usable tables. The runtime tests restore historical captures into independent temporary databases and use the actual segment producer to create and drop collections. Changes to service schemas do not require regenerating a release recipe.

Resolved-storage snapshot version 1 retains its exact-instance fingerprint. Version 2 binds the storage paths and reports the service migration protocol. The services apply their migrations before a signed upgrade becomes ready. The update manager never reads SQLite schemas or migration history for version 2.

`published-e5f1ba46.zip` pins the original Windows line-ending and channel-layout regression to the recipe shipped before the Core and Auth migrations merged into PR 913. The archive contains that recipe and the Core and Auth SQLite schema dumps produced at `c19265f18017124bb5e897136d6bb5d8821728ca`. Both databases came from the isolated owners above. The dumps retain SQLite virtual-table definitions and Core migration history and omit application rows. Restoring them reproduces the Core digest `3f24e3ad…`, the Auth digest `6c64686b…` and the published aggregate profile `format-v2-e5f1ba46…`.
