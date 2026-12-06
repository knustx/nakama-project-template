package survival

import (
	"errors"
	"reflect"
	"testing"
)

func TestStartBuild(t *testing.T) {
	rules := defaultTuning()
	farmCost := rules.Buildings[producerFood].Cost[resourceWood]

	t.Run("charges the cost and queues the job", func(t *testing.T) {
		b, _ := freshBase(t)
		next, out, err := startBuild(b, startBuildRequest{RequestID: "j1", Building: producerFood}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		if next.Balances[resourceWood] != b.Balances[resourceWood]-farmCost {
			t.Fatalf("wood = %d", next.Balances[resourceWood])
		}
		if len(next.Queue) != 1 || next.Queue[0].JobID != "j1" || next.Queue[0].FinishUnix != t0+rules.Buildings[producerFood].BuildSeconds {
			t.Fatalf("queue = %+v", next.Queue)
		}
		if out.Cost[resourceWood] != farmCost || out.FinishUnix != next.Queue[0].FinishUnix {
			t.Fatalf("outcome = %+v", out)
		}
		if len(b.Queue) != 0 || b.Balances[resourceWood] == next.Balances[resourceWood] {
			t.Fatal("startBuild modified the base it was given")
		}
	})

	rejections := []struct {
		name  string
		setup func(*base)
		req   startBuildRequest
		want  error
	}{
		{"unknown building", func(*base) {}, startBuildRequest{RequestID: "j", Building: "palace"}, errUnknownBuilding},
		{"cannot afford, one short", func(b *base) { b.Balances[resourceWood] = farmCost - 1 }, startBuildRequest{RequestID: "j", Building: producerFood}, errCannotAfford},
		{"queue full", func(b *base) {
			b.Queue = []queueEntry{{JobID: "x", Reserved: map[string]int64{}}, {JobID: "y", Reserved: map[string]int64{}}}
		}, startBuildRequest{RequestID: "j", Building: producerFood}, errQueueFull},
	}
	for _, tc := range rejections {
		t.Run(tc.name, func(t *testing.T) {
			b, _ := freshBase(t)
			tc.setup(&b)
			before := cloneBase(b)
			next, _, err := startBuild(b, tc.req, at(0), rules)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if !reflect.DeepEqual(next, before) {
				t.Fatal("a rejected command must leave the base unchanged")
			}
		})
	}

	t.Run("exactly affordable succeeds", func(t *testing.T) {
		b, _ := freshBase(t)
		b.Balances[resourceWood] = farmCost
		next, _, err := startBuild(b, startBuildRequest{RequestID: "j", Building: producerFood}, at(0), rules)
		if err != nil || next.Balances[resourceWood] != 0 {
			t.Fatalf("err = %v, wood = %d", err, next.Balances[resourceWood])
		}
	})
}

// Cancel and complete conserve resources: whatever a job charged is either
// refunded in full (cancel) or turned into a building (complete), never both and
// never neither (I10).
func TestCancelJob(t *testing.T) {
	b, rules := freshBase(t)
	started, out, err := startBuild(b, startBuildRequest{RequestID: "j1", Building: producerFood}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("refunds what the job charged", func(t *testing.T) {
		next, c, err := cancelJob(started, cancelJobRequest{RequestID: "c1", JobID: "j1"}, at(1), rules)
		if err != nil {
			t.Fatal(err)
		}
		if len(next.Queue) != 0 {
			t.Fatalf("queue = %+v", next.Queue)
		}
		if !reflect.DeepEqual(next.Balances, b.Balances) {
			t.Fatalf("balances after cancel %v, want the originals %v", next.Balances, b.Balances)
		}
		if c.Refunded[resourceWood] != out.Cost[resourceWood] {
			t.Fatalf("refunded %v, charged %v", c.Refunded, out.Cost)
		}
	})

	t.Run("a partial refund policy refunds the share", func(t *testing.T) {
		half := rules
		half.CancelRefundPercent = 50
		next, c, _ := cancelJob(started, cancelJobRequest{RequestID: "c1", JobID: "j1"}, at(1), half)
		if c.Refunded[resourceWood] != out.Cost[resourceWood]/2 {
			t.Fatalf("refunded %v", c.Refunded)
		}
		if next.Balances[resourceWood] != started.Balances[resourceWood]+out.Cost[resourceWood]/2 {
			t.Fatalf("balance = %d", next.Balances[resourceWood])
		}
	})

	t.Run("unknown job is rejected and changes nothing", func(t *testing.T) {
		next, _, err := cancelJob(started, cancelJobRequest{RequestID: "c1", JobID: "nope"}, at(1), rules)
		if !errors.Is(err, errJobNotFound) || !reflect.DeepEqual(next, started) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a completed job cannot be cancelled or refunded", func(t *testing.T) {
		done := advance(started, at(out.FinishUnix-t0+1), rules)
		if done.Buildings[producerFood] != 2 {
			t.Fatalf("job did not complete: %s", describeBase(done))
		}
		if _, _, err := cancelJob(done, cancelJobRequest{RequestID: "c1", JobID: "j1"}, at(out.FinishUnix-t0+1), rules); !errors.Is(err, errJobNotFound) {
			t.Fatalf("err = %v, want errJobNotFound", err)
		}
	})
}

func TestTrain(t *testing.T) {
	rules := defaultTuning()
	perUnit := rules.TrainCost[resourceFood]

	t.Run("charges for every unit and queues the batch", func(t *testing.T) {
		b, _ := freshBase(t)
		next, out, err := train(b, trainRequest{RequestID: "t1", Quantity: 3}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		if next.Balances[resourceFood] != b.Balances[resourceFood]-3*perUnit {
			t.Fatalf("food = %d", next.Balances[resourceFood])
		}
		want := t0 + 3*rules.TrainSecondsPerUnit
		if len(next.Queue) != 1 || next.Queue[0].Kind != kindTrain || next.Queue[0].Quantity != 3 || next.Queue[0].FinishUnix != want {
			t.Fatalf("queue = %+v, want a train job finishing at %d", next.Queue, want)
		}
		if out.Cost[resourceFood] != 3*perUnit || out.FinishUnix != want {
			t.Fatalf("outcome = %+v", out)
		}
		if next.Units.Ready != b.Units.Ready {
			t.Fatal("units arrive when the batch finishes, not when it starts")
		}
	})

	rejections := []struct {
		name  string
		setup func(*base)
		req   trainRequest
		want  error
	}{
		{"zero units", func(*base) {}, trainRequest{RequestID: "t", Quantity: 0}, errBadBatch},
		{"negative units", func(*base) {}, trainRequest{RequestID: "t", Quantity: -2}, errBadBatch},
		{"over the batch limit", func(*base) {}, trainRequest{RequestID: "t", Quantity: rules.MaxTrainBatch + 1}, errBadBatch},
		{"cannot afford, one unit short", func(b *base) { b.Balances[resourceFood] = 2*perUnit - 1 }, trainRequest{RequestID: "t", Quantity: 2}, errCannotAfford},
		{"queue full", func(b *base) {
			b.Queue = []queueEntry{{JobID: "x", Reserved: map[string]int64{}}, {JobID: "y", Reserved: map[string]int64{}}}
		}, trainRequest{RequestID: "t", Quantity: 1}, errQueueFull},
	}
	for _, tc := range rejections {
		t.Run(tc.name, func(t *testing.T) {
			b, _ := freshBase(t)
			tc.setup(&b)
			before := cloneBase(b)
			next, _, err := train(b, tc.req, at(0), rules)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if !reflect.DeepEqual(next, before) {
				t.Fatal("a rejected command must leave the base unchanged")
			}
		})
	}

	t.Run("the largest batch exactly affordable succeeds", func(t *testing.T) {
		b, _ := freshBase(t)
		b.Balances[resourceFood] = rules.MaxTrainBatch * perUnit
		if _, _, err := train(b, trainRequest{RequestID: "t", Quantity: rules.MaxTrainBatch}, at(0), rules); err != nil {
			t.Fatal(err)
		}
	})
}

func TestTrainingCompletesIntoReadyUnits(t *testing.T) {
	b, rules := freshBase(t)
	b, out, err := train(b, trainRequest{RequestID: "t1", Quantity: 4}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}
	finish := out.FinishUnix - t0
	if got := advance(b, at(finish-1), rules); got.Units.Ready != b.Units.Ready || len(got.Queue) != 1 {
		t.Fatalf("one second before: %s", describeBase(got))
	}
	got := advance(b, at(finish), rules)
	if got.Units.Ready != b.Units.Ready+4 || len(got.Queue) != 0 {
		t.Fatalf("at the finish: ready %d, queue %d", got.Units.Ready, len(got.Queue))
	}
}

func TestAdvanceIsAdditiveWithTraining(t *testing.T) {
	b, rules := freshBase(t)
	var err error
	if b, _, err = train(b, trainRequest{RequestID: "t1", Quantity: 5}, at(0), rules); err != nil {
		t.Fatal(err)
	}
	if b, _, err = startBuild(b, startBuildRequest{RequestID: "b1", Building: producerWood}, at(0), rules); err != nil {
		t.Fatal(err)
	}
	once := advance(b, at(10_000), rules)
	for _, cut := range []int64{1, 44, 45, 49, 50, 51, 3600} {
		if twice := advance(advance(b, at(cut), rules), at(10_000), rules); !reflect.DeepEqual(once, twice) {
			t.Fatalf("via t+%d:\n once  %s\n twice %s", cut, describeBase(once), describeBase(twice))
		}
	}
}

func TestCancelRefundsTrainingToo(t *testing.T) {
	b, rules := freshBase(t)
	started, out, err := train(b, trainRequest{RequestID: "t1", Quantity: 2}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}
	next, _, err := cancelJob(started, cancelJobRequest{RequestID: "c1", JobID: "t1"}, at(1), rules)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(next.Balances, b.Balances) || len(next.Queue) != 0 || next.Units.Ready != b.Units.Ready {
		t.Fatalf("after cancel: %s (charged %v)", describeBase(next), out.Cost)
	}
}

func TestHeal(t *testing.T) {
	rules := defaultTuning()
	perUnit := rules.HealCost[resourceFood]
	hurt := func(n int64) base {
		b, _ := freshBase(t)
		b.Units.Wounded = n
		return b
	}

	t.Run("charges per unit and queues the batch, leaving them wounded until it finishes", func(t *testing.T) {
		b := hurt(6)
		next, out, err := heal(b, healRequest{RequestID: "h1", Quantity: 4}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		if next.Balances[resourceFood] != b.Balances[resourceFood]-4*perUnit || out.Cost[resourceFood] != 4*perUnit {
			t.Fatalf("cost: %v", out.Cost)
		}
		if next.Units.Wounded != 6 || next.Units.Ready != b.Units.Ready {
			t.Fatal("units are healed when the batch finishes, not when it starts")
		}
		want := t0 + 4*rules.HealSecondsPerUnit
		if len(next.Queue) != 1 || next.Queue[0].Kind != kindHeal || next.Queue[0].FinishUnix != want || out.FinishUnix != want {
			t.Fatalf("queue = %+v", next.Queue)
		}
	})

	t.Run("completion moves them from wounded to ready, once", func(t *testing.T) {
		b, _, _ := heal(hurt(6), healRequest{RequestID: "h1", Quantity: 4}, at(0), rules)
		finish := 4 * rules.HealSecondsPerUnit
		if got := advance(b, at(finish-1), rules); got.Units.Wounded != 6 {
			t.Fatalf("one second before: wounded %d", got.Units.Wounded)
		}
		got := advance(b, at(finish), rules)
		if got.Units.Wounded != 2 || got.Units.Ready != b.Units.Ready+4 || len(got.Queue) != 0 {
			t.Fatalf("at the finish: %s", describeBase(got))
		}
		if again := advance(got, at(finish+1000), rules); again.Units != got.Units {
			t.Fatal("completed healing must not apply again")
		}
	})

	t.Run("a batch cannot cover wounded units another batch already covers", func(t *testing.T) {
		b, _, _ := heal(hurt(6), healRequest{RequestID: "h1", Quantity: 4}, at(0), rules)
		if _, _, err := heal(b, healRequest{RequestID: "h2", Quantity: 3}, at(0), rules); !errors.Is(err, errNotEnoughWounded) {
			t.Fatalf("3 more with only 2 uncovered: %v", err)
		}
		if _, _, err := heal(b, healRequest{RequestID: "h2", Quantity: 2}, at(0), rules); err != nil {
			t.Fatalf("exactly the 2 uncovered: %v", err)
		}
	})

	rejections := []struct {
		name string
		b    base
		req  healRequest
		want error
	}{
		{"nobody is wounded", hurt(0), healRequest{RequestID: "h", Quantity: 1}, errNotEnoughWounded},
		{"more than are wounded", hurt(2), healRequest{RequestID: "h", Quantity: 3}, errNotEnoughWounded},
		{"zero", hurt(5), healRequest{RequestID: "h", Quantity: 0}, errBadBatch},
		{"over the batch limit", hurt(500), healRequest{RequestID: "h", Quantity: rules.MaxHealBatch + 1}, errBadBatch},
	}
	for _, tc := range rejections {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			before := cloneBase(tc.b)
			next, _, err := heal(tc.b, tc.req, at(0), rules)
			if !errors.Is(err, tc.want) || !reflect.DeepEqual(next, before) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}

	t.Run("cancelling refunds the cost and leaves them wounded", func(t *testing.T) {
		b := hurt(6)
		started, _, _ := heal(b, healRequest{RequestID: "h1", Quantity: 4}, at(0), rules)
		next, _, err := cancelJob(started, cancelJobRequest{RequestID: "c", JobID: "h1"}, at(1), rules)
		if err != nil || next.Units.Wounded != 6 || !reflect.DeepEqual(next.Balances, b.Balances) {
			t.Fatalf("err = %v, after: %s", err, describeBase(next))
		}
	})
}

// The heal rule never queues more than are wounded, so a heal job larger than the wounded
// pool means the base was edited or corrupted. Completing it must not make wounded
// negative or create units from nothing.
func TestHealCompletionNeverGoesBelowZeroWounded(t *testing.T) {
	b, rules := freshBase(t)
	b.Units.Wounded = 1
	b.Queue = []queueEntry{{JobID: "h", Kind: kindHeal, Target: unitTrooper, Quantity: 3, FinishUnix: t0 + 10, Reserved: map[string]int64{}}}
	ready := b.Units.Ready

	got := advance(b, at(10), rules)
	if got.Units.Wounded != 0 || got.Units.Ready != ready+1 {
		t.Fatalf("wounded %d, ready %d (was %d): only the 1 wounded unit can be healed", got.Units.Wounded, got.Units.Ready, ready)
	}
}
