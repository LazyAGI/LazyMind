package desktopupdate

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
)

// AwaitCDCInstall never claims the transaction. Wait outside the admission
// locks so the source can pause, persist installing, and stop. The caller
// must still pass through its normal locked handoff and policy checks.
func AwaitCDCInstall(ctx context.Context, root string, pending *NativeRecord, in io.Reader, out io.Writer) (*NativeRecord, error) {
	if pending.Phase != "pending" || pending.HandoffActor != nil {
		return nil, failure("update_transaction_conflict", nil)
	}
	if err := json.NewEncoder(out).Encode(map[string]string{"status": "preflight_ready", "transactionId": pending.TransactionID}); err != nil {
		return nil, err
	}
	var signal [1]byte
	if _, err := io.ReadFull(in, signal[:]); err != nil || signal[0] != '1' {
		return nil, failure("update_transaction_conflict", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	current, err := ReadNativeRecord(root)
	if err != nil || current == nil {
		return nil, failure("update_transaction_conflict", err)
	}
	expected := *pending
	expected.Phase = "installing"
	if expected.Platform == "windows" && digestPattern.MatchString(current.BootID) {
		expected.BootID = current.BootID
	}
	if !reflect.DeepEqual(&expected, current) {
		return nil, failure("update_transaction_conflict", nil)
	}
	return current, nil
}
