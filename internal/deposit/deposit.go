// Package deposit is the reference for a command that spends, is safe to retry, and
// has a result that arrives later with the player offline. The player locks coins
// now, and the worker credits the coins plus interest when the term ends.
//
// One open_deposit call commits, in a single MultiUpdate:
//
//   - the wallet debit,
//   - the player's deposit book (version-checked),
//   - the request receipt (created with version "*"), and
//   - the due work that will pay the deposit out (created with version "*").
//
// The server rejects a wallet update that would leave a balance negative
// (runtime.WalletNegativeError) and rolls the whole commit back, so two concurrent
// deposits cannot spend the same coins. The balance check in openDeposit exists to
// give the client a clear message first. The version-checked book is what protects
// the rules that live in the book itself, such as the cap on open deposits: a
// competing open makes one of the two commits fail, and the retry re-reads the book.
//
// matureDeposit pays the deposit when it is due. It runs inside the due work
// worker, which commits its effect together with the delete of the due record.
package deposit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/heroiclabs/nakama-common/runtime"

	"github.com/knustx/nakama-project-template/internal/duework"
	"github.com/knustx/nakama-project-template/internal/receipt"
	"github.com/knustx/nakama-project-template/internal/rpcutil"
)

const (
	rpcID = "open_deposit"

	Collection     = "deposit"
	depositKeyBook = "book"
	dueKind        = "deposit_mature"

	depositStateOpen = "open"
	depositStatePaid = "paid"

	depositOp        = "open_deposit"
	depositMaxWrites = 3

	notificationCodeDepositMatured = 1002

	// Placeholder tuning. A game replaces these and records them in its game document.
	depositMinAmount     = 10
	depositMaxAmount     = 10000
	depositMaxOpen       = 5
	depositTerm          = 60 * time.Second
	depositKeepPaid      = 24 * time.Hour // How long a paid deposit stays in the book.
	depositPayoutPercent = 110            // Integer percent: no floating point in money.
)

// deposit is one locked amount.
type deposit struct {
	ID            string `json:"id"` // The request ID that opened it.
	Amount        int64  `json:"amount"`
	Payout        int64  `json:"payout"`
	OpenedAtUnix  int64  `json:"opened_at_unix"`
	MaturesAtUnix int64  `json:"matures_at_unix"`
	State         string `json:"state"`
}

// depositBook is the player's record of deposits. Revision bumps on every change.
type depositBook struct {
	Revision int64     `json:"revision"`
	Deposits []deposit `json:"deposits"`
}

type openDepositRequest struct {
	RequestID string `json:"request_id"`
	Amount    int64  `json:"amount"`
}

type openDepositOutcome struct {
	DepositID     string `json:"deposit_id"`
	Amount        int64  `json:"amount"`
	Payout        int64  `json:"payout"`
	MaturesAtUnix int64  `json:"matures_at_unix"`
}

// depositDuePayload is what the due work carries: enough to find the deposit.
type depositDuePayload struct {
	UserID    string `json:"user_id"`
	DepositID string `json:"deposit_id"`
}

var (
	errDepositAmount  = runtime.NewError(fmt.Sprintf("amount must be between %d and %d", depositMinAmount, depositMaxAmount), 3) // INVALID_ARGUMENT
	errDepositFunds   = runtime.NewError("not enough coins", 9)                                                                  // FAILED_PRECONDITION
	errDepositTooMany = runtime.NewError(fmt.Sprintf("at most %d deposits can be open at once", depositMaxOpen), 9)              // FAILED_PRECONDITION
	errDepositIDInUse = runtime.NewError("a deposit with this request_id already exists", 6)                                     // ALREADY_EXISTS
)

// depositPayout is the amount credited when a deposit of amount matures.
func depositPayout(amount int64) int64 {
	return amount * depositPayoutPercent / 100
}

// openDeposit validates a request against the book and balance, both already read,
// and returns the new book and the response. It is pure: no clock, no nk. The coin
// debit is the caller's to commit, and equals the outcome's Amount.
func openDeposit(book depositBook, balance int64, req openDepositRequest, now time.Time) (depositBook, openDepositOutcome, error) {
	if req.Amount < depositMinAmount || req.Amount > depositMaxAmount {
		return book, openDepositOutcome{}, errDepositAmount
	}
	open := 0
	for _, d := range book.Deposits {
		if d.ID == req.RequestID {
			return book, openDepositOutcome{}, errDepositIDInUse
		}
		if d.State == depositStateOpen {
			open++
		}
	}
	if open >= depositMaxOpen {
		return book, openDepositOutcome{}, errDepositTooMany
	}
	if balance < req.Amount {
		return book, openDepositOutcome{}, errDepositFunds
	}

	d := deposit{
		ID:            req.RequestID,
		Amount:        req.Amount,
		Payout:        depositPayout(req.Amount),
		OpenedAtUnix:  now.Unix(),
		MaturesAtUnix: now.Add(depositTerm).Unix(),
		State:         depositStateOpen,
	}
	next := depositBook{Revision: book.Revision + 1, Deposits: append(pruneDeposits(book.Deposits, now), d)}
	return next, openDepositOutcome{DepositID: d.ID, Amount: d.Amount, Payout: d.Payout, MaturesAtUnix: d.MaturesAtUnix}, nil
}

// pruneDeposits returns a copy of deposits without the paid ones that matured more
// than depositKeepPaid before now, so the book (read and rewritten by every command)
// does not grow without bound. Open deposits are always kept. A pruned deposit can no
// longer be found by its ID, but a repeat of its request is still answered from its
// receipt, which is checked first.
func pruneDeposits(deposits []deposit, now time.Time) []deposit {
	horizon := now.Add(-depositKeepPaid).Unix()
	kept := make([]deposit, 0, len(deposits))
	for _, d := range deposits {
		if d.State == depositStatePaid && d.MaturesAtUnix < horizon {
			continue
		}
		kept = append(kept, d)
	}
	return kept
}

// payDeposit marks the open deposit with the given ID as paid. It returns the new
// book, the payout to credit, and true. It returns false when the deposit is missing
// or already paid, which means the due work is stale and nothing may be credited.
func payDeposit(book depositBook, id string) (depositBook, int64, bool) {
	for i, d := range book.Deposits {
		if d.ID != id || d.State != depositStateOpen {
			continue
		}
		deposits := append([]deposit{}, book.Deposits...)
		deposits[i].State = depositStatePaid
		return depositBook{Revision: book.Revision + 1, Deposits: deposits}, d.Payout, true
	}
	return book, 0, false
}

// rpcOpenDeposit locks coins for the deposit term. The client sends a request ID, so
// a retry after a lost response returns the first outcome instead of locking twice.
func rpcOpenDeposit(ctx context.Context, logger runtime.Logger, _ *sql.DB, nk runtime.NakamaModule, payload string) (string, error) {
	userID, ok := ctx.Value(runtime.RUNTIME_CTX_USER_ID).(string)
	if !ok || userID == "" {
		return "", rpcutil.ErrNoUserID
	}
	var req openDepositRequest
	if err := rpcutil.DecodeStrict(payload, &req); err != nil {
		return "", runtime.NewError("invalid request", 3)
	}
	if !receipt.ValidRequestID(req.RequestID) {
		return "", receipt.ErrRequestIDInvalid
	}

	now := time.Now().UTC()
	var outcome json.RawMessage
	if err := rpcutil.RetryOnConflict(depositMaxWrites, func() error {
		out, err := openDepositOnce(ctx, nk, userID, req, now)
		if err != nil {
			return err
		}
		outcome = out
		return nil
	}); err != nil {
		if rtErr, ok := rpcutil.ClientError(err); ok {
			return "", rtErr
		}
		if errors.Is(err, runtime.ErrStorageRejectedVersion) {
			// Retries ran out against competing writes. The receipt makes a resend safe.
			return "", rpcutil.ErrConflictRetry
		}
		logger.Error("open_deposit failed: %v", err)
		return "", rpcutil.ErrInternal
	}
	return string(outcome), nil
}

// openDepositOnce is one attempt: read, decide, commit. A version conflict means
// something changed what the decision depended on, so the caller runs it again from
// the reads.
func openDepositOnce(ctx context.Context, nk runtime.NakamaModule, userID string, req openDepositRequest, now time.Time) (json.RawMessage, error) {
	argsHash, err := receipt.HashArgs(depositOp, req)
	if err != nil {
		return nil, err
	}

	objects, err := nk.StorageRead(ctx, []*runtime.StorageRead{
		{Collection: Collection, Key: depositKeyBook, UserID: userID},
		receipt.Read(userID, req.RequestID),
	})
	if err != nil {
		return nil, fmt.Errorf("read deposit state: %w", err)
	}

	// A repeat of a request that already committed: return what the client missed.
	if recorded, found, err := receipt.Check(rpcutil.FindObject(objects, receipt.Collection, req.RequestID), depositOp, argsHash); err != nil || found {
		return recorded, err
	}

	var book depositBook
	bookVersion := "*" // Create only if absent.
	if obj := rpcutil.FindObject(objects, Collection, depositKeyBook); obj != nil {
		if err := json.Unmarshal([]byte(obj.GetValue()), &book); err != nil {
			return nil, fmt.Errorf("decode deposit book: %w", err)
		}
		bookVersion = obj.GetVersion()
	}

	balance, err := coinBalance(ctx, nk, userID)
	if err != nil {
		return nil, err
	}

	next, outcome, err := openDeposit(book, balance, req, now)
	if err != nil {
		return nil, err // A rule rejection meant for the client.
	}

	outcomeJSON, err := json.Marshal(outcome)
	if err != nil {
		return nil, fmt.Errorf("marshal outcome: %w", err)
	}
	bookJSON, err := json.Marshal(next)
	if err != nil {
		return nil, fmt.Errorf("marshal deposit book: %w", err)
	}
	receiptW, err := receipt.Write(userID, req.RequestID, receipt.Receipt{Op: depositOp, ArgsHash: argsHash, Outcome: outcomeJSON, CreatedAtUnix: now.Unix()})
	if err != nil {
		return nil, err
	}
	dueW, err := duework.Schedule(dueKind, []string{userID, req.RequestID}, time.Unix(outcome.MaturesAtUnix, 0), now.UnixNano(), depositDuePayload{UserID: userID, DepositID: req.RequestID})
	if err != nil {
		return nil, err
	}

	// One commit: the debit, the book, the receipt, and the due work, or nothing.
	if _, _, err := nk.MultiUpdate(ctx,
		nil,
		[]*runtime.StorageWrite{
			{
				Collection:      Collection,
				Key:             depositKeyBook,
				UserID:          userID,
				Value:           string(bookJSON),
				Version:         bookVersion,
				PermissionRead:  1, // Owner read.
				PermissionWrite: 0, // No client write.
			},
			receiptW,
			dueW,
		},
		nil,
		[]*runtime.WalletUpdate{{
			UserID:    userID,
			Changeset: map[string]int64{"coins": -outcome.Amount},
			Metadata:  map[string]interface{}{"reason": "deposit_open", "deposit_id": req.RequestID},
		}},
		true,
	); err != nil {
		var negative *runtime.WalletNegativeError
		if errors.As(err, &negative) {
			return nil, errDepositFunds // The balance changed after it was read.
		}
		return nil, err
	}
	return outcomeJSON, nil
}

// matureDeposit is the due work handler: it credits a deposit that has come due. It
// returns an empty effect when the deposit is missing or already paid. The worker
// commits the effect and deletes the due record in one transaction.
func matureDeposit(ctx context.Context, logger runtime.Logger, nk runtime.NakamaModule, w duework.Work, _ time.Time) (duework.Effect, error) {
	var p depositDuePayload
	if err := json.Unmarshal(w.Payload, &p); err != nil {
		// A payload we cannot read will never become readable. Drop the item.
		logger.Error("Dropping deposit due work with unreadable payload: %v", err)
		return duework.Effect{}, nil
	}

	objects, err := nk.StorageRead(ctx, []*runtime.StorageRead{{Collection: Collection, Key: depositKeyBook, UserID: p.UserID}})
	if err != nil {
		return duework.Effect{}, fmt.Errorf("read deposit book: %w", err)
	}
	obj := rpcutil.FindObject(objects, Collection, depositKeyBook)
	if obj == nil {
		return duework.Effect{}, nil
	}
	var book depositBook
	if err := json.Unmarshal([]byte(obj.GetValue()), &book); err != nil {
		return duework.Effect{}, fmt.Errorf("decode deposit book: %w", err)
	}

	next, payout, ok := payDeposit(book, p.DepositID)
	if !ok {
		return duework.Effect{}, nil // Stale or already applied.
	}
	bookJSON, err := json.Marshal(next)
	if err != nil {
		return duework.Effect{}, fmt.Errorf("marshal deposit book: %w", err)
	}

	return duework.Effect{
		Writes: []*runtime.StorageWrite{{
			Collection:      Collection,
			Key:             depositKeyBook,
			UserID:          p.UserID,
			Value:           string(bookJSON),
			Version:         obj.GetVersion(),
			PermissionRead:  1,
			PermissionWrite: 0,
		}},
		Wallets: []*runtime.WalletUpdate{{
			UserID:    p.UserID,
			Changeset: map[string]int64{"coins": payout},
			Metadata:  map[string]interface{}{"reason": "deposit_matured", "deposit_id": p.DepositID},
		}},
		After: func() {
			if err := nk.NotificationsSend(ctx, []*runtime.NotificationSend{{
				Code:       notificationCodeDepositMatured,
				Content:    map[string]interface{}{"deposit_id": p.DepositID, "coins": payout},
				Persistent: true,
				Sender:     "", // Server sent.
				Subject:    "Your deposit has matured!",
				UserID:     p.UserID,
			}}); err != nil {
				// The payout is committed. A client that misses this recovers from its wallet.
				logger.Warn("NotificationsSend error after deposit payout: %v", err)
			}
		},
	}, nil
}

// coinBalance returns the player's coin balance from their wallet.
func coinBalance(ctx context.Context, nk runtime.NakamaModule, userID string) (int64, error) {
	account, err := nk.AccountGetId(ctx, userID)
	if err != nil {
		return 0, fmt.Errorf("read account: %w", err)
	}
	return walletCoins(account.GetWallet())
}

// walletCoins reads the "coins" balance from the wallet JSON an account carries. A
// missing key is a zero balance.
func walletCoins(walletJSON string) (int64, error) {
	if walletJSON == "" {
		return 0, nil
	}
	var wallet map[string]int64
	if err := json.Unmarshal([]byte(walletJSON), &wallet); err != nil {
		return 0, fmt.Errorf("decode wallet: %w", err)
	}
	return wallet["coins"], nil
}

// Register registers the open_deposit RPC and binds the due-work kind that pays a
// deposit out. Call it before the worker's Register.
func Register(initializer runtime.Initializer, worker *duework.Worker) error {
	worker.Handle(dueKind, matureDeposit)
	return initializer.RegisterRpc(rpcID, rpcOpenDeposit)
}
