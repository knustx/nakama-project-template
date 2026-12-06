package survival

import (
	"time"

	"github.com/heroiclabs/nakama-common/runtime"
)

var (
	errUnknownBuilding  = runtime.NewError("unknown building", 3)                                     // INVALID_ARGUMENT
	errBadBatch         = runtime.NewError("invalid training batch size", 3)                          // INVALID_ARGUMENT
	errQueueFull        = runtime.NewError("the build queue is full", 9)                              // FAILED_PRECONDITION
	errCannotAfford     = runtime.NewError("not enough resources", 9)                                 // FAILED_PRECONDITION
	errNotEnoughWounded = runtime.NewError("not enough wounded units to heal", 9)                     // FAILED_PRECONDITION
	errJobNotFound      = runtime.NewError("no such job: it may have completed or been cancelled", 5) // NOT_FOUND
)

// The timed jobs on the queue: constructing a building and training units. Both
// charge up front, keep what they charged in Reserved, and are completed by advance.

type startBuildRequest struct {
	RequestID string `json:"request_id"`
	Building  string `json:"building"`
}

type startBuildOutcome struct {
	JobID      string           `json:"job_id"`
	Building   string           `json:"building"`
	FinishUnix int64            `json:"finish_unix"`
	Cost       map[string]int64 `json:"cost"`
}

// startBuild validates and starts a build job on a base that has already been
// advanced to now. It charges the cost, which the job keeps as Reserved so a cancel
// can refund it, and returns the new base and the outcome with the cost charged.
// A rejection leaves the base unchanged.
func startBuild(b base, req startBuildRequest, now time.Time, rules tuning) (base, startBuildOutcome, error) {
	rule, ok := rules.Buildings[req.Building]
	if !ok {
		return b, startBuildOutcome{}, errUnknownBuilding
	}
	if err := canQueue(b, rule.Cost, rules); err != nil {
		return b, startBuildOutcome{}, err
	}

	finish := now.Unix() + rule.BuildSeconds
	next := enqueue(b, queueEntry{
		JobID:        req.RequestID,
		Kind:         kindBuild,
		Target:       req.Building,
		Reserved:     copyMap(rule.Cost),
		FinishUnix:   finish,
		RuleRevision: rules.RuleRevision,
	})
	return next, startBuildOutcome{JobID: req.RequestID, Building: req.Building, FinishUnix: finish, Cost: copyMap(rule.Cost)}, nil
}

type trainRequest struct {
	RequestID string `json:"request_id"`
	Quantity  int64  `json:"quantity"`
}

type trainOutcome struct {
	JobID      string           `json:"job_id"`
	Quantity   int64            `json:"quantity"`
	FinishUnix int64            `json:"finish_unix"`
	Cost       map[string]int64 `json:"cost"`
}

// train starts a training batch on a base that has already been advanced to now.
// The batch charges its cost up front and the units arrive, as ready, when it
// finishes. A rejection leaves the base unchanged.
func train(b base, req trainRequest, now time.Time, rules tuning) (base, trainOutcome, error) {
	if req.Quantity < 1 || req.Quantity > rules.MaxTrainBatch {
		return b, trainOutcome{}, errBadBatch
	}
	cost := make(map[string]int64, len(rules.TrainCost))
	for res, perUnit := range rules.TrainCost {
		cost[res] = perUnit * req.Quantity
	}
	if err := canQueue(b, cost, rules); err != nil {
		return b, trainOutcome{}, err
	}

	finish := now.Unix() + rules.TrainSecondsPerUnit*req.Quantity
	next := enqueue(b, queueEntry{
		JobID:        req.RequestID,
		Kind:         kindTrain,
		Target:       unitTrooper,
		Quantity:     req.Quantity,
		Reserved:     copyMap(cost),
		FinishUnix:   finish,
		RuleRevision: rules.RuleRevision,
	})
	return next, trainOutcome{JobID: req.RequestID, Quantity: req.Quantity, FinishUnix: finish, Cost: cost}, nil
}

type healRequest struct {
	RequestID string `json:"request_id"`
	Quantity  int64  `json:"quantity"`
}

type healOutcome struct {
	JobID      string           `json:"job_id"`
	Quantity   int64            `json:"quantity"`
	FinishUnix int64            `json:"finish_unix"`
	Cost       map[string]int64 `json:"cost"`
}

// queuedHeals is how many wounded units are already covered by heal jobs on the queue.
func queuedHeals(b base) int64 {
	var n int64
	for _, e := range b.Queue {
		if e.Kind == kindHeal {
			n += e.Quantity
		}
	}
	return n
}

// heal starts a healing batch for wounded units, on a base already advanced to now. The
// units stay wounded, and unavailable, until the batch finishes, and a batch can only
// cover wounded units that no other heal job already covers. A rejection leaves the base
// unchanged.
func heal(b base, req healRequest, now time.Time, rules tuning) (base, healOutcome, error) {
	if req.Quantity < 1 || req.Quantity > rules.MaxHealBatch {
		return b, healOutcome{}, errBadBatch
	}
	if req.Quantity > b.Units.Wounded-queuedHeals(b) {
		return b, healOutcome{}, errNotEnoughWounded
	}
	cost := make(map[string]int64, len(rules.HealCost))
	for res, perUnit := range rules.HealCost {
		cost[res] = perUnit * req.Quantity
	}
	if err := canQueue(b, cost, rules); err != nil {
		return b, healOutcome{}, err
	}

	finish := now.Unix() + rules.HealSecondsPerUnit*req.Quantity
	next := enqueue(b, queueEntry{
		JobID:        req.RequestID,
		Kind:         kindHeal,
		Target:       unitTrooper,
		Quantity:     req.Quantity,
		Reserved:     copyMap(cost),
		FinishUnix:   finish,
		RuleRevision: rules.RuleRevision,
	})
	return next, healOutcome{JobID: req.RequestID, Quantity: req.Quantity, FinishUnix: finish, Cost: cost}, nil
}

// canQueue reports why a job costing cost cannot be queued on b, or nil if it can.
func canQueue(b base, cost map[string]int64, rules tuning) error {
	if len(b.Queue) >= rules.QueueSlots {
		return errQueueFull
	}
	for res, c := range cost {
		if b.Balances[res] < c {
			return errCannotAfford
		}
	}
	return nil
}

// enqueue returns a copy of b with the job queued and its Reserved cost charged.
func enqueue(b base, job queueEntry) base {
	next := cloneBase(b)
	for res, c := range job.Reserved {
		next.Balances[res] -= c
	}
	next.Queue = append(next.Queue, job)
	return next
}

type cancelJobRequest struct {
	RequestID string `json:"request_id"`
	JobID     string `json:"job_id"`
}

type cancelJobOutcome struct {
	JobID    string           `json:"job_id"`
	Refunded map[string]int64 `json:"refunded"`
}

// cancelJob removes a queued job, of either kind, from a base that has already been
// advanced to now, and refunds the policy share of what it charged. A job that
// already completed is gone from the queue, so cancelling it is rejected rather than
// charged for or refunded twice (I10). A rejection leaves the base unchanged.
func cancelJob(b base, req cancelJobRequest, _ time.Time, rules tuning) (base, cancelJobOutcome, error) {
	idx := -1
	for i, e := range b.Queue {
		if e.JobID == req.JobID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return b, cancelJobOutcome{}, errJobNotFound
	}

	next := cloneBase(b)
	job := next.Queue[idx]
	next.Queue = append(next.Queue[:idx], next.Queue[idx+1:]...)
	refunded := make(map[string]int64, len(job.Reserved))
	for _, res := range sortedKeys(job.Reserved) {
		refund := job.Reserved[res] * rules.CancelRefundPercent / 100
		next.Balances[res] += refund
		refunded[res] = refund
	}
	return next, cancelJobOutcome{JobID: job.JobID, Refunded: refunded}, nil
}
