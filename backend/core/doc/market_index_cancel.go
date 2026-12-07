package doc

import (
	"context"
	"net/http"
	"slices"
	"time"

	"gorm.io/gorm"
)

type MarketIndexCancelResult struct {
	Canceled, Running, Unknown int
}

type MarketIndexCancelPlan struct {
	attempts []marketIndexReadAttempt
	unknown  int
}

// PreparePrebuiltMarketIndexCancel captures the current Core attempts in the
// same transaction that stops dispatch. No Worker reads or calls are made here.
func PreparePrebuiltMarketIndexCancel(ctx context.Context, db *gorm.DB, scope MarketIndexReadScope) (MarketIndexCancelPlan, error) {
	observed, attempts, err := readPrebuiltMarketIndexAttempts(ctx, db, []MarketIndexReadScope{scope})
	if err != nil {
		return MarketIndexCancelPlan{}, err
	}
	return MarketIndexCancelPlan{attempts: attempts[scope.InstallJobID], unknown: observed[scope.InstallJobID].Unknown}, nil
}

// CancelPrebuiltMarketIndexes cancels only the snapshotted tasks that are
// still waiting. A concurrent retry cannot replace the tasks in this plan.
func CancelPrebuiltMarketIndexes(r *http.Request, plan MarketIndexCancelPlan) (MarketIndexCancelResult, error) {
	attempts := slices.Clone(plan.attempts)
	unknown := MarketIndexCancelResult{Unknown: plan.unknown + len(attempts)}
	if err := loadMarketIndexReceipts(r.Context(), attempts); err != nil {
		return unknown, err
	}

	requested := false
	for _, attempt := range attempts {
		if r.Context().Err() != nil {
			break
		}
		if attempt.status == "WAITING" {
			requested = true
			_ = callExternalSuspendJob(r, ExternalCancelTaskRequest{TaskID: attempt.key.task})
		}
	}
	if requested {
		// A timeout can lose an accepted cancellation, and a worker can claim a
		// task before the cancel request reaches the queue. Read the exact receipts again.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Second)
		defer cancel()
		if err := loadMarketIndexWorkerStatuses(ctx, attempts); err != nil {
			return unknown, err
		}
	}
	result := MarketIndexCancelResult{Unknown: plan.unknown}
	for _, attempt := range attempts {
		switch attempt.status {
		case "CANCELED", "CANCELLED":
			result.Canceled++
		case "WORKING":
			result.Running++
		case "SUCCESS", "FAILED":
		default:
			result.Unknown++
		}
	}
	return result, nil
}
