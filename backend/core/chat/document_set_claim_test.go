package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"lazymind/core/common/orm"
)

func TestDocumentSetClaimConcurrent(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := newChatExecutionTestDB(t).DB
	scope := documentSet{{DatasetID: "library", DocumentID: "source", SHA256: strings.Repeat("1", 64)}}
	c := orm.Conversation{ID: "reader", ChatExecutor: ChatExecutorLazyMind, BaseModel: orm.BaseModel{CreateUserID: "alice"}}
	scope.bind(&c)
	if err := db.Create(&c).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ext, _ := json.Marshal(map[string]any{"document_context": scope.context()})
	// Two windows have already read the same conversation before either registers its turn.
	claim := func(histories []orm.ChatHistory, regenerate bool) chatPersistTarget {
		raw := map[string]any{}
		if regenerate {
			raw["action"] = chatActionRegeneration
		}
		target := resolvePersistTarget(histories, raw, len(histories)+1)
		target.documentTurn = newDocumentTurn(c.CreateUserID, scope, histories)
		return target
	}
	runPair := func(target chatPersistTarget) orm.ChatHistory {
		t.Helper()
		start := make(chan struct{})
		results := make(chan error, 2)
		for _, id := range []string{"left", "right"} {
			go func(label string) {
				hid := label
				if target.IsRegeneration {
					hid = target.HistoryID
					label = "retry-" + label
				}
				<-start
				results <- registerForkableHistoryRun(ctx, db, c.ID, hid, "run-"+label, "question", target, ext)
			}(id)
		}
		close(start)
		a, b := <-results, <-results
		var rows []orm.ChatHistory
		if err := db.Where("conversation_id=?", c.ID).Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || (a == nil) == (b == nil) || !errors.Is(errors.Join(a, b), errDocumentScope) {
			t.Fatalf("expected one winning run; errors %v/%v, rows=%d", a, b, len(rows))
		}
		return rows[0]
	}
	first := claim(nil, false)
	h := runPair(first)
	markDone := func() {
		if err := db.Model(&h).Update("run_status", "completed").Error; err != nil {
			t.Fatal(err)
		}
	}
	markDone()
	if err := registerForkableHistoryRun(ctx, db, c.ID, "slow", "late", "question", first, ext); err == nil {
		t.Fatal("accepted stale next after completion")
	}
	retry := claim([]orm.ChatHistory{h}, true)
	next := claim([]orm.ChatHistory{h}, false)
	h = runPair(retry)
	// A stale non-streaming retry must not clobber the accepted run's cache.
	cache := newRunDecisionTestStore(t)
	if err := setChatRuntimeStatus(ctx, cache, c.ID, h.ID, "generating", "", h.RunID, nil); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	handleNonStreamChat(response, ctx, db, cache, "", map[string]any{}, c.ID, "question", retry, ext)
	status, err := getChatStatus(ctx, cache, c.ID, h.ID)
	if response.Code != http.StatusConflict || err != nil || status == nil || status.RunID != h.RunID || status.Status != "generating" {
		t.Fatalf("lost accepted cache entry: status=%+v err=%v http=%v", status, err, response.Code)
	}
	if err := registerForkableHistoryRun(ctx, db, c.ID, "new", "during", "question", next, ext); err == nil {
		t.Fatal("accepted next during regeneration")
	}
	markDone()
	if err := registerForkableHistoryRun(ctx, db, c.ID, h.ID, "stale", "question", retry, ext); err == nil {
		t.Fatal("stale regeneration replaced newer answer")
	}
	if err := registerForkableHistoryRun(ctx, db, c.ID, "new", "after", "question", next, ext); err == nil {
		t.Fatal("accepted next built from obsolete answer")
	}
	if err := registerForkableHistoryRun(ctx, db, c.ID, "new", "fresh", "question", claim([]orm.ChatHistory{h}, false), ext); err != nil {
		t.Fatalf("fresh next: %v", err)
	}
}

// Exercise the PostgreSQL branch without a DSN or a PostgreSQL connection.
// The temporary SQLite pool supplies only Begin/Commit. All dialect-specific
// statements are compiled by GORM in dry-run mode and never executed.
func TestDocumentSetClaimPostgresLockOrder(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	local := orm.OpenTestDB(t)
	pool, err := local.DB.DB()
	if err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	var queries []string
	var transaction gorm.ConnPool
	trace := func(tx *gorm.DB) {
		if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
			t.Fatal("read outside transaction")
		}
		if transaction != nil && transaction != tx.Statement.ConnPool {
			t.Fatal("transaction changed")
		}
		transaction = tx.Statement.ConnPool
		queries = append(queries, tx.Statement.SQL.String())
	}
	if err := db.Callback().Query().After("gorm:query").Register("test:reader_queries", trace); err != nil {
		t.Fatal(err)
	}
	if err := db.Callback().Raw().After("gorm:raw").Register("test:reader_raw", trace); err != nil {
		t.Fatal(err)
	}
	scope := documentSet{{DatasetID: "a", DocumentID: "d"}}
	c := orm.Conversation{ID: "reader", ChatExecutor: ChatExecutorLazyMind, BaseModel: orm.BaseModel{CreateUserID: "owner"}}
	scope.bind(&c)
	err = conversationCheckpoint(context.Background(), db, c.ID, func(tx *gorm.DB) error {
		return checkDocumentTurn(tx, c, "new", chatPersistTarget{Seq: 1, documentTurn: newDocumentTurn(c.CreateUserID, scope, nil)})
	})
	if err != nil || len(queries) != 3 || !strings.Contains(queries[0], "SET LOCAL lock_timeout") || !strings.Contains(queries[1], "conversations") || !strings.Contains(queries[1], "FOR UPDATE") || !strings.Contains(queries[2], "chat_histories") || !strings.Contains(queries[2], "ORDER BY seq DESC LIMIT") {
		t.Fatalf("queries %v, err %v", queries, err)
	}
}
