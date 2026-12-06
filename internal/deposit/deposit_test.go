package deposit

import (
	"errors"
	"testing"
	"time"
)

func TestDepositPayout(t *testing.T) {
	tests := []struct{ amount, want int64 }{
		{0, 0},
		{10, 11},
		{100, 110},
		{15, 16}, // Integer math rounds down: 15 * 110 / 100 = 16.5 -> 16.
		{depositMaxAmount, depositMaxAmount * depositPayoutPercent / 100},
	}
	for _, tc := range tests {
		if got := depositPayout(tc.amount); got != tc.want {
			t.Errorf("depositPayout(%d) = %d, want %d", tc.amount, got, tc.want)
		}
	}
}

func TestOpenDeposit(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	openN := func(n int) depositBook {
		var b depositBook
		for i := 0; i < n; i++ {
			b.Deposits = append(b.Deposits, deposit{ID: string(rune('a' + i)), State: depositStateOpen})
		}
		return b
	}
	tests := []struct {
		name    string
		book    depositBook
		balance int64
		req     openDepositRequest
		wantErr error
	}{
		{"valid", depositBook{}, 500, openDepositRequest{"r1", 100}, nil},
		{"minimum amount", depositBook{}, 500, openDepositRequest{"r1", depositMinAmount}, nil},
		{"below minimum", depositBook{}, 500, openDepositRequest{"r1", depositMinAmount - 1}, errDepositAmount},
		{"maximum amount", depositBook{}, depositMaxAmount, openDepositRequest{"r1", depositMaxAmount}, nil},
		{"above maximum", depositBook{}, 1 << 40, openDepositRequest{"r1", depositMaxAmount + 1}, errDepositAmount},
		{"negative amount", depositBook{}, 500, openDepositRequest{"r1", -50}, errDepositAmount},
		{"balance exactly the amount", depositBook{}, 100, openDepositRequest{"r1", 100}, nil},
		{"balance one short", depositBook{}, 99, openDepositRequest{"r1", 100}, errDepositFunds},
		{"empty wallet", depositBook{}, 0, openDepositRequest{"r1", 100}, errDepositFunds},
		{"one below the open cap", openN(depositMaxOpen - 1), 500, openDepositRequest{"r1", 100}, nil},
		{"at the open cap", openN(depositMaxOpen), 500, openDepositRequest{"r1", 100}, errDepositTooMany},
		{"paid deposits do not count toward the cap",
			depositBook{Deposits: append(openN(depositMaxOpen-1).Deposits, deposit{ID: "p", State: depositStatePaid, MaturesAtUnix: 1_000_000})}, 500, openDepositRequest{"r1", 100}, nil},
		{"id already used", depositBook{Deposits: []deposit{{ID: "r1", State: depositStatePaid}}}, 500, openDepositRequest{"r1", 100}, errDepositIDInUse},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := len(tc.book.Deposits)
			next, out, err := openDeposit(tc.book, tc.balance, tc.req, now)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr != nil {
				if next.Revision != tc.book.Revision || len(next.Deposits) != before {
					t.Fatal("a rejected request must leave the book unchanged")
				}
				return
			}
			if next.Revision != tc.book.Revision+1 || len(next.Deposits) != before+1 {
				t.Fatalf("book after = %+v", next)
			}
			if len(tc.book.Deposits) != before {
				t.Fatal("openDeposit must not modify the book it was given")
			}
			got := next.Deposits[len(next.Deposits)-1]
			if got.ID != tc.req.RequestID || got.State != depositStateOpen || got.Amount != tc.req.Amount {
				t.Errorf("new deposit = %+v", got)
			}
			if out.Payout != depositPayout(tc.req.Amount) || out.Amount != tc.req.Amount {
				t.Errorf("outcome = %+v", out)
			}
			if want := now.Add(depositTerm).Unix(); out.MaturesAtUnix != want || got.MaturesAtUnix != want {
				t.Errorf("matures at %d / %d, want %d", out.MaturesAtUnix, got.MaturesAtUnix, want)
			}
		})
	}
}

func TestPruneDeposits(t *testing.T) {
	now := time.Unix(10_000_000, 0)
	horizon := now.Add(-depositKeepPaid).Unix()
	in := []deposit{
		{ID: "open-old", State: depositStateOpen, MaturesAtUnix: horizon - 1000},
		{ID: "paid-old", State: depositStatePaid, MaturesAtUnix: horizon - 1},
		{ID: "paid-at-horizon", State: depositStatePaid, MaturesAtUnix: horizon},
		{ID: "paid-recent", State: depositStatePaid, MaturesAtUnix: now.Unix()},
	}
	got := pruneDeposits(in, now)
	var ids []string
	for _, d := range got {
		ids = append(ids, d.ID)
	}
	want := []string{"open-old", "paid-at-horizon", "paid-recent"}
	if len(ids) != len(want) {
		t.Fatalf("kept %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("kept %v, want %v", ids, want)
		}
	}
	if len(in) != 4 {
		t.Fatal("pruneDeposits must not modify its argument")
	}
	if got := pruneDeposits(nil, now); len(got) != 0 {
		t.Fatalf("nil input kept %v", got)
	}
}

func TestOpenDepositPrunesOldPaidDeposits(t *testing.T) {
	now := time.Unix(10_000_000, 0)
	book := depositBook{Deposits: []deposit{{ID: "old", State: depositStatePaid, MaturesAtUnix: now.Add(-2 * depositKeepPaid).Unix()}}}
	next, _, err := openDeposit(book, 500, openDepositRequest{"r1", 100}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Deposits) != 1 || next.Deposits[0].ID != "r1" {
		t.Fatalf("book after = %+v, want only the new deposit", next.Deposits)
	}
}

func TestPayDeposit(t *testing.T) {
	book := depositBook{Revision: 4, Deposits: []deposit{
		{ID: "open", Payout: 110, State: depositStateOpen},
		{ID: "done", Payout: 55, State: depositStatePaid},
	}}

	t.Run("pays an open deposit once", func(t *testing.T) {
		next, payout, ok := payDeposit(book, "open")
		if !ok || payout != 110 {
			t.Fatalf("ok=%v payout=%d", ok, payout)
		}
		if next.Revision != 5 || next.Deposits[0].State != depositStatePaid {
			t.Fatalf("book after = %+v", next)
		}
		if book.Deposits[0].State != depositStateOpen {
			t.Fatal("payDeposit must not modify the book it was given")
		}
		// Applying the same due work again, against the updated book, credits nothing.
		if _, payout, ok := payDeposit(next, "open"); ok || payout != 0 {
			t.Fatalf("second application: ok=%v payout=%d", ok, payout)
		}
	})
	t.Run("an already paid deposit is stale", func(t *testing.T) {
		if _, payout, ok := payDeposit(book, "done"); ok || payout != 0 {
			t.Fatalf("ok=%v payout=%d", ok, payout)
		}
	})
	t.Run("a missing deposit is stale", func(t *testing.T) {
		if _, _, ok := payDeposit(book, "nope"); ok {
			t.Fatal("expected no match")
		}
		if _, _, ok := payDeposit(depositBook{}, "open"); ok {
			t.Fatal("expected no match in an empty book")
		}
	})
}

func TestWalletCoins(t *testing.T) {
	tests := []struct {
		name    string
		wallet  string
		want    int64
		wantErr bool
	}{
		{"has coins", `{"coins": 250, "gems": 3}`, 250, false},
		{"no coins key", `{"gems": 3}`, 0, false},
		{"empty string", ``, 0, false},
		{"empty object", `{}`, 0, false},
		{"not json", `nope`, 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := walletCoins(tc.wallet)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("got %d, err %v; want %d, wantErr %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}
