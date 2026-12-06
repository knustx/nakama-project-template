package survival

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

const unitMilli = int64(1000)

// duel returns an attacker at (0,0) with 20 ready units, and a defender at (2,2) with 3,
// both unshielded, four tiles apart. The defender holds 1000 of each resource.
func duel(t *testing.T) (att, def base, rules tuning) {
	t.Helper()
	rules = defaultTuning()
	att = newBase(at(0), rules)
	att.Units.Ready, att.ProtectedUntilUnix = 20, 0
	def = newBase(at(0), rules)
	def.X, def.Y, def.ProtectedUntilUnix, def.Units.Ready = 2, 2, 0, 3
	def.Balances = map[string]int64{resourceFood: 1000 * unitMilli, resourceWood: 1000 * unitMilli}
	return att, def, rules
}

func TestAttackDispatch(t *testing.T) {
	t.Run("sends the units, breaks the shield, and marks the defender", func(t *testing.T) {
		att, def, rules := duel(t)
		att.ProtectedUntilUnix = t0 + 99999
		next, hit, exp, err := attack(att, def, "att", attackRequest{RequestID: "a1", TargetUserID: "def", Units: 8}, at(0), rules)
		if err != nil {
			t.Fatal(err)
		}
		if next.Units.Ready != 12 || next.Units.Away != 8 || next.ProtectedUntilUnix != 0 {
			t.Fatalf("attacker: %s", describeBase(next))
		}
		want := t0 + 4*rules.MarchSecondsPerTile
		if exp.Kind != expAttack || exp.TargetUserID != "def" || exp.X != 2 || exp.Y != 2 || exp.ArriveUnix != want {
			t.Fatalf("expedition = %+v, want arrival at %d", exp, want)
		}
		if len(hit.Incoming) != 1 || hit.Incoming[0] != (incoming{ID: "a1", AttackerID: "att", ArriveUnix: want}) {
			t.Fatalf("incoming = %+v", hit.Incoming)
		}
		if len(def.Incoming) != 0 || att.Units.Ready != 20 || att.ProtectedUntilUnix == 0 {
			t.Fatal("attack modified its inputs")
		}
	})

	t.Run("a shield that outlasts the march rejects it, one that ends on arrival does not", func(t *testing.T) {
		att, def, rules := duel(t)
		arrive := t0 + 4*rules.MarchSecondsPerTile
		def.ProtectedUntilUnix = arrive + 1
		if _, _, _, err := attack(att, def, "att", attackRequest{RequestID: "a", TargetUserID: "def", Units: 5}, at(0), rules); !errors.Is(err, errTargetProtected) {
			t.Fatalf("shield until arrival+1: %v", err)
		}
		def.ProtectedUntilUnix = arrive
		if _, _, _, err := attack(att, def, "att", attackRequest{RequestID: "a", TargetUserID: "def", Units: 5}, at(0), rules); err != nil {
			t.Fatalf("shield ending exactly at arrival: %v", err)
		}
	})

	rejections := []struct {
		name   string
		setup  func(att, def *base)
		target string
		units  int64
		want   error
	}{
		{"no target", func(*base, *base) {}, "", 5, errNoSuchPlayer},
		{"yourself", func(*base, *base) {}, "att", 5, errAttackSelf},
		{"an ally", func(a, d *base) { a.AllianceID, d.AllianceID = "g1", "g1" }, "def", 5, errFriendlyFire},
		{"more units than are ready", func(*base, *base) {}, "def", 21, errNotEnoughUnits},
		{"no units", func(*base, *base) {}, "def", 0, errNotEnoughUnits},
		{"too many expeditions out", func(a, _ *base) { a.Expeditions = []expedition{{ID: "x"}, {ID: "y"}} }, "def", 5, errTooManyExpeditions},
	}
	for _, tc := range rejections {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			att, def, rules := duel(t)
			tc.setup(&att, &def)
			bA, bD := cloneBase(att), cloneBase(def)
			nA, nD, _, err := attack(att, def, "att", attackRequest{RequestID: "a", TargetUserID: tc.target, Units: tc.units}, at(0), rules)
			if !errors.Is(err, tc.want) || !reflect.DeepEqual(nA, bA) || !reflect.DeepEqual(nD, bD) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}

	t.Run("two alliances' members may fight, and players with no alliance may", func(t *testing.T) {
		att, def, rules := duel(t)
		att.AllianceID, def.AllianceID = "g1", "g2"
		if _, _, _, err := attack(att, def, "att", attackRequest{RequestID: "a", TargetUserID: "def", Units: 5}, at(0), rules); err != nil {
			t.Fatalf("rival alliances: %v", err)
		}
		att.AllianceID, def.AllianceID = "", ""
		if _, _, _, err := attack(att, def, "att", attackRequest{RequestID: "a", TargetUserID: "def", Units: 5}, at(0), rules); err != nil {
			t.Fatalf("no alliances: %v", err)
		}
	})
}

func TestRemoveIncoming(t *testing.T) {
	_, def, _ := duel(t)
	def.Incoming = []incoming{{ID: "a", AttackerID: "x"}, {ID: "b", AttackerID: "x"}, {ID: "c", AttackerID: "x"}}
	got := removeIncoming(def, "x", "b")
	if len(got.Incoming) != 2 || got.Incoming[0].ID != "a" || got.Incoming[1].ID != "c" {
		t.Fatalf("incoming = %+v", got.Incoming)
	}
	if len(def.Incoming) != 3 {
		t.Fatal("removeIncoming modified its input")
	}
	if again := removeIncoming(got, "x", "zzz"); len(again.Incoming) != 2 {
		t.Fatal("removing an unknown ID must change nothing")
	}
}

func TestDefenders(t *testing.T) {
	_, def, rules := duel(t)
	def.Heroes = map[string]heroState{
		"guard":   {Level: 1, Status: heroIdle},
		"warlord": {Level: 1, Status: heroIdle},
		"hurt":    {Level: 1, Status: heroWounded},
		"away":    {Level: 1, Status: heroAway},
	}
	p := defenders(def, rules)
	if p.Units != 3 || !p.HasHero || p.Hero.ID != "warlord" {
		t.Fatalf("party = %+v: the strongest idle hero should lead", p)
	}

	def.Heroes = map[string]heroState{"hurt": {Level: 1, Status: heroWounded}, "away": {Level: 1, Status: heroAway}}
	if p := defenders(def, rules); p.HasHero {
		t.Fatalf("a wounded or away hero must not defend: %+v", p)
	}

	// Equal heroes: the lowest ID, never map order.
	def.Heroes = map[string]heroState{"trapper": {Level: 1, Status: heroIdle}, "orderly": {Level: 1, Status: heroIdle}}
	want := defenders(def, rules).Hero.ID
	for i := 0; i < 50; i++ {
		if got := defenders(def, rules).Hero.ID; got != want {
			t.Fatalf("defender choice changed between calls: %s then %s", want, got)
		}
	}
}

func TestLootFrom(t *testing.T) {
	rules := defaultTuning()
	vault := rules.VaultProtected[resourceFood]
	rich := map[string]int64{resourceFood: vault + 1000*unitMilli, resourceWood: vault + 1000*unitMilli}

	t.Run("a share of what is above the vault", func(t *testing.T) {
		got := lootFrom(rich, 1<<40, rules)
		want := 1000 * unitMilli * rules.LootPct / 100
		if got[resourceFood] != want || got[resourceWood] != want {
			t.Fatalf("loot = %v, want %d of each", got, want)
		}
	})
	t.Run("the vault is never touched", func(t *testing.T) {
		if got := lootFrom(map[string]int64{resourceFood: vault, resourceWood: vault - 1}, 1<<40, rules); got != nil {
			t.Fatalf("a base holding only its vault loses %v", got)
		}
		if got := lootFrom(map[string]int64{resourceFood: vault + 100}, 1<<40, rules); got[resourceFood] != 100*rules.LootPct/100 {
			t.Fatalf("loot = %v", got)
		}
	})
	t.Run("capacity limits it, in resource order", func(t *testing.T) {
		got := lootFrom(rich, 150*unitMilli, rules)
		var total int64
		for _, v := range got {
			total += v
		}
		if total != 150*unitMilli {
			t.Fatalf("took %d with a capacity of %d: %v", total, 150*unitMilli, got)
		}
		if got[resourceFood] != 150*unitMilli {
			t.Fatalf("the first resource takes the capacity first: %v", got)
		}
	})
	t.Run("no capacity or nothing to take gives nil", func(t *testing.T) {
		if lootFrom(rich, 0, rules) != nil || lootFrom(nil, 100, rules) != nil {
			t.Fatal("expected nil")
		}
	})
}

func TestStrike(t *testing.T) {
	_, def, rules := duel(t)
	strong := party{Units: 20}
	bigDef := cloneBase(def)
	bigDef.Units.Ready = 40

	t.Run("a shield still up at the arrival time blocks it, one that ends at that second does not", func(t *testing.T) {
		d := cloneBase(def)
		d.ProtectedUntilUnix = t0 + 100
		if res := strike(strong, d, at(99), 1, rules); !res.Blocked {
			t.Fatal("shielded at +99")
		}
		if res := strike(strong, d, at(100), 1, rules); res.Blocked {
			t.Fatal("a shield ending at +100 is down at +100 (I13)")
		}
	})

	t.Run("a blocked attack costs nothing and takes nothing", func(t *testing.T) {
		d := cloneBase(def)
		d.ProtectedUntilUnix = t0 + 1000
		res := strike(strong, d, at(5), 1, rules)
		if !res.Blocked || res.Victory || res.AttDead+res.AttWounded+res.DefDead+res.DefWounded != 0 || res.Loot != nil || res.AttHeroWounded {
			t.Fatalf("%+v", res)
		}
	})

	t.Run("no defenders at all: the attackers win and take loot", func(t *testing.T) {
		d := cloneBase(def)
		d.Units.Ready = 0
		res := strike(strong, d, at(5), 1, rules)
		if !res.Victory || res.DefDead+res.DefWounded != 0 || res.Loot == nil {
			t.Fatalf("%+v", res)
		}
	})

	t.Run("a strong attack beats a weak garrison", func(t *testing.T) {
		for seed := int64(0); seed < 100; seed++ {
			res := strike(strong, def, at(5), seed, rules)
			if !res.Victory || res.Loot == nil || res.AttHeroWounded {
				t.Fatalf("seed %d: %+v", seed, res)
			}
			if res.DefDead+res.DefWounded < 1 {
				t.Fatalf("seed %d: a beaten garrison lost nobody: %+v", seed, res)
			}
		}
	})

	t.Run("a weak attack is beaten, loses at least half, and takes nothing", func(t *testing.T) {
		for seed := int64(0); seed < 100; seed++ {
			res := strike(party{Units: 10}, bigDef, at(5), seed, rules)
			if res.Victory || res.Loot != nil {
				t.Fatalf("seed %d: %+v", seed, res)
			}
			if lost := res.AttDead + res.AttWounded; lost < 4 {
				t.Fatalf("seed %d: lost only %d of 10", seed, lost)
			}
		}
	})

	t.Run("the same seed gives the same result", func(t *testing.T) {
		for seed := int64(0); seed < 50; seed++ {
			a, b := strike(strong, def, at(5), seed, rules), strike(strong, def, at(5), seed, rules)
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("seed %d: %+v vs %+v", seed, a, b)
			}
		}
	})

	t.Run("loot is bounded by what the survivors can carry", func(t *testing.T) {
		for seed := int64(0); seed < 50; seed++ {
			res := strike(party{Units: 12}, def, at(5), seed, rules)
			if !res.Victory {
				continue
			}
			var total int64
			for _, v := range res.Loot {
				total += v
			}
			survivors := 12 - res.AttDead - res.AttWounded
			if total > survivors*rules.CarryPerUnit {
				t.Fatalf("seed %d: took %d with %d survivors", seed, total, survivors)
			}
		}
	})

	t.Run("a ranger leader carries more away", func(t *testing.T) {
		d := cloneBase(def)
		d.Units.Ready = 0
		plain := strike(party{Units: 5}, d, at(5), 1, rules)
		ranger := heroParty(t, "trapper", 1, 0, 5)
		withRanger := strike(ranger, d, at(5), 1, rules)
		sum := func(m map[string]int64) (n int64) {
			for _, v := range m {
				n += v
			}
			return n
		}
		if sum(withRanger.Loot) <= sum(plain.Loot) {
			t.Fatalf("a ranger should carry more: %d vs %d", sum(withRanger.Loot), sum(plain.Loot))
		}
	})

	t.Run("a defending hero is wounded when the attackers win, an attacking hero when they lose", func(t *testing.T) {
		d := cloneBase(def)
		d.Heroes = map[string]heroState{"guard": {Level: 1, Status: heroIdle}}
		win := strike(party{Units: 20}, d, at(5), 1, rules)
		if !win.Victory || !win.DefHeroWounded || win.DefHeroID != "guard" {
			t.Fatalf("%+v", win)
		}
		d.Units.Ready = 60
		lose := strike(heroParty(t, "trapper", 1, 0, 1), d, at(5), 1, rules)
		if lose.Victory || !lose.AttHeroWounded || lose.DefHeroWounded {
			t.Fatalf("%+v", lose)
		}
	})

	t.Run("the winning side loses little and the losing side loses at least half, on both sides", func(t *testing.T) {
		for seed := int64(0); seed < 100; seed++ {
			// A garrison of 40 holds against 10 attackers: the defenders are the winners.
			held := strike(party{Units: 10}, bigDef, at(5), seed, rules)
			if held.Victory {
				t.Fatalf("seed %d: 10 attackers beat 40 defenders", seed)
			}
			if lost := held.DefDead + held.DefWounded; lost > 40*50/100 {
				t.Fatalf("seed %d: the winning garrison lost %d of 40", seed, lost)
			}
			if lost := held.AttDead + held.AttWounded; lost < 10*50/100 {
				t.Fatalf("seed %d: the losing attackers lost only %d of 10", seed, lost)
			}

			// 60 attackers crush a garrison of 10: now the defenders are the losers.
			d := cloneBase(def)
			d.Units.Ready = 10
			crushed := strike(party{Units: 60}, d, at(5), seed, rules)
			if !crushed.Victory {
				t.Fatalf("seed %d: 60 attackers lost to 10 defenders", seed)
			}
			if lost := crushed.DefDead + crushed.DefWounded; lost < 10*50/100 {
				t.Fatalf("seed %d: the losing garrison lost only %d of 10", seed, lost)
			}
			if lost := crushed.AttDead + crushed.AttWounded; lost > 60*50/100 {
				t.Fatalf("seed %d: the winning attackers lost %d of 60", seed, lost)
			}
		}
	})

	t.Run("a close fight costs the winner a lot and the loser more: exact numbers", func(t *testing.T) {
		r := rules
		r.RollSpreadPct = 0 // no swing, so the powers meet exactly as they are
		unit := power(r.UnitAttack, r.UnitDefense, r.UnitHealth)
		if unit != 90 {
			t.Skip("the numbers below assume 90 power per unit")
		}

		// 80 attackers (7200) against 100 defenders (9000): the defenders win narrowly.
		// Defenders, winning: ratio 80, so they lose 40% of 100. Attackers, losing: ratio 125,
		// so they lose 62% of 80.
		d := cloneBase(def)
		d.Units.Ready = 100
		held := strike(party{Units: 80}, d, at(5), 1, r)
		if held.Victory || held.DefDead+held.DefWounded != 40 || held.AttDead+held.AttWounded != 49 {
			t.Fatalf("defenders won narrowly: defenders lost %d (want 40), attackers lost %d (want 49): %+v",
				held.DefDead+held.DefWounded, held.AttDead+held.AttWounded, held)
		}

		// 100 attackers (9000) against 90 defenders (8100): the attackers win narrowly.
		// Attackers, winning: ratio 90, so they lose 45% of 100. Defenders, losing: ratio 111,
		// so they lose 55% of 90.
		d.Units.Ready = 90
		won := strike(party{Units: 100}, d, at(5), 1, r)
		if !won.Victory || won.AttDead+won.AttWounded != 45 || won.DefDead+won.DefWounded != 49 {
			t.Fatalf("attackers won narrowly: attackers lost %d (want 45), defenders lost %d (want 49): %+v",
				won.AttDead+won.AttWounded, won.DefDead+won.DefWounded, won)
		}
	})

	t.Run("casualties never exceed a side's units", func(t *testing.T) {
		for units := int64(1); units <= 30; units++ {
			for _, defUnits := range []int64{0, 1, 5, 30, 80} {
				d := cloneBase(def)
				d.Units.Ready = defUnits
				for seed := int64(0); seed < 10; seed++ {
					res := strike(party{Units: units}, d, at(5), seed, rules)
					if res.AttDead+res.AttWounded > units || res.DefDead+res.DefWounded > defUnits {
						t.Fatalf("%d v %d seed %d: %+v", units, defUnits, seed, res)
					}
				}
			}
		}
	})
}

func TestApplyDefence(t *testing.T) {
	_, def, rules := duel(t)
	def.Incoming = []incoming{{ID: "a1", AttackerID: "att", ArriveUnix: t0 + 24}}
	def.Heroes = map[string]heroState{"guard": {Level: 1, Status: heroIdle}}
	due := at(24)
	raid := strikeResult{Victory: true, DefDead: 1, DefWounded: 1, DefHeroID: "guard", DefHeroWounded: true,
		Loot: map[string]int64{resourceFood: 5000}}

	t.Run("a raid takes the casualties and loot, wounds the hero, shields the base, and reports", func(t *testing.T) {
		next := applyDefence(def, "att", "a1", raid, due, rules)
		if len(next.Incoming) != 0 {
			t.Fatal("the incoming entry must be gone")
		}
		if next.Units.Ready != def.Units.Ready-2 || next.Units.Wounded != def.Units.Wounded+1 {
			t.Fatalf("units: %+v", next.Units)
		}
		if next.Balances[resourceFood] != def.Balances[resourceFood]-5000 {
			t.Fatalf("food = %d", next.Balances[resourceFood])
		}
		if h := next.Heroes["guard"]; h.Status != heroWounded || h.WoundedUntilUnix != t0+24+rules.HeroWoundSeconds {
			t.Fatalf("hero = %+v", h)
		}
		if next.ProtectedUntilUnix != t0+24+rules.HitProtectionSeconds {
			t.Fatalf("shield until +%d", next.ProtectedUntilUnix-t0)
		}
		r := next.Reports[len(next.Reports)-1]
		if r.Outcome != reportRaided || r.AttackerID != "att" || r.UnitsLost != 2 || r.Wounded != 1 || r.Looted[resourceFood] != 5000 {
			t.Fatalf("report = %+v", r)
		}
		if len(def.Incoming) != 1 || def.Units.Ready != 3 {
			t.Fatal("applyDefence modified its input")
		}
	})

	t.Run("an existing longer shield is kept", func(t *testing.T) {
		d := cloneBase(def)
		d.ProtectedUntilUnix = t0 + 10*rules.HitProtectionSeconds
		if next := applyDefence(d, "att", "a1", raid, due, rules); next.ProtectedUntilUnix != d.ProtectedUntilUnix {
			t.Fatal("a raid must never shorten a shield")
		}
	})

	t.Run("a defended attack costs the defenders but gives no shield and keeps the loot", func(t *testing.T) {
		held := strikeResult{Victory: false, DefDead: 0, DefWounded: 1}
		next := applyDefence(def, "att", "a1", held, due, rules)
		if next.ProtectedUntilUnix != def.ProtectedUntilUnix || next.Balances[resourceFood] != def.Balances[resourceFood] {
			t.Fatalf("shield %d, food %d", next.ProtectedUntilUnix, next.Balances[resourceFood])
		}
		if r := next.Reports[len(next.Reports)-1]; r.Outcome != reportDefended || r.UnitsLost != 1 {
			t.Fatalf("report = %+v", r)
		}
		if next.Heroes["guard"].Status != heroIdle {
			t.Fatal("a hero on the winning side stays idle")
		}
	})

	t.Run("a blocked attack changes nothing but the report and the incoming entry", func(t *testing.T) {
		next := applyDefence(def, "att", "a1", strikeResult{Blocked: true}, due, rules)
		if next.Units != def.Units || !reflect.DeepEqual(next.Balances, def.Balances) || next.ProtectedUntilUnix != def.ProtectedUntilUnix {
			t.Fatal("a blocked attack must not cost the defender anything")
		}
		if r := next.Reports[len(next.Reports)-1]; r.Outcome != reportBlocked || len(next.Incoming) != 0 {
			t.Fatalf("report = %+v incoming %v", r, next.Incoming)
		}
	})

	t.Run("only the newest reports are kept", func(t *testing.T) {
		d := cloneBase(def)
		for i := 0; i < maxReports+5; i++ {
			d = applyDefence(d, "att", "x", strikeResult{Blocked: true}, at(int64(i)), rules)
		}
		if len(d.Reports) != maxReports || d.Reports[0].AtUnix != t0+5 || d.Reports[maxReports-1].AtUnix != t0+int64(maxReports+4) {
			t.Fatalf("kept %d reports, first at +%d", len(d.Reports), d.Reports[0].AtUnix-t0)
		}
	})
}

func attackedBases(t *testing.T) (att, def base, exp expedition, rules tuning) {
	t.Helper()
	att, def, rules = duel(t)
	att, def, exp, err := attack(att, def, "att", attackRequest{RequestID: "a1", TargetUserID: "def", Units: 14}, at(0), rules)
	if err != nil {
		t.Fatal(err)
	}
	return att, def, exp, rules
}

func TestResolveAttack(t *testing.T) {
	due := func(exp expedition) time.Time { return time.Unix(exp.ArriveUnix, 0) }

	t.Run("a landed attack sends the party home and updates both bases", func(t *testing.T) {
		att, def, exp, rules := attackedBases(t)
		nAtt, nDef, resolved, ok := resolveAttack(att, "att", "a1", exp.Revision, &def, due(exp), 7, rules)
		if !ok || nDef == nil {
			t.Fatal("attack not applied")
		}
		if resolved.Phase != phaseReturning || resolved.Revision != exp.Revision+1 || resolved.Outcome == "" {
			t.Fatalf("expedition = %+v", resolved)
		}
		if resolved.HomeUnix != exp.ArriveUnix+marchSeconds(att.X, att.Y, def.X, def.Y, rules) {
			t.Fatalf("home at +%d", resolved.HomeUnix-t0)
		}
		if len(nDef.Incoming) != 0 || len(nDef.Reports) != 1 || nDef.Revision != def.Revision+1 || nAtt.Revision != att.Revision+1 {
			t.Fatalf("defender %s", describeBase(*nDef))
		}
		if len(att.Expeditions) != 1 || att.Expeditions[0].Phase != phaseMarching || len(def.Incoming) != 1 {
			t.Fatal("resolveAttack modified its inputs")
		}
	})

	t.Run("a stale or already-applied attack changes nothing", func(t *testing.T) {
		att, def, exp, rules := attackedBases(t)
		for name, args := range map[string]struct {
			id  string
			rev int64
		}{"wrong revision": {"a1", exp.Revision + 1}, "unknown expedition": {"nope", exp.Revision}} {
			nA, nD, _, ok := resolveAttack(att, "att", args.id, args.rev, &def, due(exp), 7, rules)
			if ok || !reflect.DeepEqual(nA, att) || !reflect.DeepEqual(*nD, def) {
				t.Fatalf("%s: changed something", name)
			}
		}
		nAtt, nDef, resolved, _ := resolveAttack(att, "att", "a1", exp.Revision, &def, due(exp), 7, rules)
		again, againDef, _, ok := resolveAttack(nAtt, "att", "a1", exp.Revision, nDef, due(exp), 7, rules)
		if ok || !reflect.DeepEqual(again, nAtt) || !reflect.DeepEqual(*againDef, *nDef) || resolved.Phase != phaseReturning {
			t.Fatal("the second application must change nothing (I8)")
		}
	})

	t.Run("a gathering expedition is not an attack", func(t *testing.T) {
		b, exp, rules := marching(t)
		if _, _, _, ok := resolveAttack(b, "u", "e1", exp.Revision, nil, due(exp), 1, rules); ok {
			t.Fatal("resolveAttack must refuse a gathering expedition")
		}
	})

	t.Run("a target that is gone blocks the attack and the party goes home unharmed", func(t *testing.T) {
		att, _, exp, rules := attackedBases(t)
		_, nDef, resolved, ok := resolveAttack(att, "att", "a1", exp.Revision, nil, due(exp), 7, rules)
		if !ok || nDef != nil {
			t.Fatalf("ok=%v def=%v", ok, nDef)
		}
		if resolved.Outcome != outcomeBlocked || resolved.Dead != 0 || resolved.Wounded != 0 || resolved.Phase != phaseReturning {
			t.Fatalf("expedition = %+v", resolved)
		}
	})

	t.Run("a shield up at the arrival time blocks it, and the party loses nobody", func(t *testing.T) {
		att, def, exp, rules := attackedBases(t)
		def.ProtectedUntilUnix = exp.ArriveUnix + 1
		_, nDef, resolved, _ := resolveAttack(att, "att", "a1", exp.Revision, &def, due(exp), 7, rules)
		if resolved.Outcome != outcomeBlocked || resolved.Loot != nil || nDef.Reports[0].Outcome != reportBlocked {
			t.Fatalf("expedition = %+v", resolved)
		}
	})
}

// A raid moves resources and units between two players. Over the whole round trip nothing
// is created or lost: what the attacker gains the defender loses, and every unit is
// accounted for as ready, away, wounded, or dead.
func TestAttackConservesResourcesAndUnits(t *testing.T) {
	for seed := int64(0); seed < 40; seed++ {
		att, def, exp, rules := attackedBases(t)
		attUnits := att.Units.Ready + att.Units.Away + att.Units.Wounded
		defUnits := def.Units.Ready + def.Units.Wounded
		due := time.Unix(exp.ArriveUnix, 0)
		nAtt, nDef, resolved, ok := resolveAttack(advance(att, due, rules), "att", "a1", exp.Revision, ptr(advance(def, due, rules)), due, seed, rules)
		if !ok {
			t.Fatal("attack not applied")
		}
		home := time.Unix(resolved.HomeUnix, 0)
		done, _, ok := finishReturn(advance(nAtt, home, rules), "a1", resolved.Revision, home, rules)
		if !ok {
			t.Fatal("return not applied")
		}
		after := advance(*nDef, home, rules)

		// Resources: the defender lost exactly the loot, and the attacker is credited exactly
		// the loot when the party gets home.
		loot := resolved.Loot
		for _, r := range rules.Resources {
			gotDef := nDef.Balances[r]
			wantDef := advance(def, due, rules).Balances[r] - loot[r]
			if gotDef != wantDef {
				t.Fatalf("seed %d: defender %s = %d, want %d (loot %v)", seed, r, gotDef, wantDef, loot)
			}
			if gain := done.Balances[r] - advance(nAtt, home, rules).Balances[r]; gain != loot[r] {
				t.Fatalf("seed %d: attacker credited %d %s on return, loot was %d", seed, gain, r, loot[r])
			}
		}
		if got := done.Units.Ready + done.Units.Away + done.Units.Wounded + resolved.Dead; got != attUnits {
			t.Fatalf("seed %d: attacker units %d, want %d", seed, got, attUnits)
		}
		defLost := nDef.Reports[len(nDef.Reports)-1].UnitsLost
		defDead := defLost - nDef.Reports[len(nDef.Reports)-1].Wounded
		if got := after.Units.Ready + after.Units.Wounded + defDead; got != defUnits {
			t.Fatalf("seed %d: defender units %d, want %d", seed, got, defUnits)
		}
	}
}

func ptr(b base) *base { return &b }

func TestIncomingMarksAreMatchedOnTheAttackerToo(t *testing.T) {
	_, def, _ := duel(t)
	def.Incoming = []incoming{{ID: "same", AttackerID: "x", ArriveUnix: 10}, {ID: "same", AttackerID: "y", ArriveUnix: 20}}
	got := removeIncoming(def, "x", "same")
	if len(got.Incoming) != 1 || got.Incoming[0].AttackerID != "y" {
		t.Fatalf("incoming = %+v: one attacker's arrival must not clear another's mark that happens to share an ID", got.Incoming)
	}
}

// A mark is never dropped for being old: an attack the worker was slow to apply must still land.
// It is dropped only when its cause is gone, which the commands check against storage.
func TestAnIncomingMarkHoldsTheBaseHoweverLateTheWorkerIs(t *testing.T) {
	rules := defaultTuning()
	b, _ := freshBase(t)
	b.Incoming = []incoming{{ID: "e", AttackerID: "x", ArriveUnix: t0 + 100}}
	for _, late := range []int64{101, 3600, 3 * 24 * 3600, 365 * 24 * 3600} {
		if step, ok := overdueStep(b, at(late)); !ok || step != t0+100 {
			t.Fatalf("%ds late: overdueStep = (+%d, %v), want the mark to hold the base", late-100, step-t0, ok)
		}
		if got := advance(b, at(late), rules); len(got.Incoming) != 1 {
			t.Fatalf("%ds late: advance dropped the mark for being old", late-100)
		}
	}
	if _, ok := overdueStep(b, at(99)); ok {
		t.Fatal("a mark not yet due must not hold the base")
	}
}

func TestOverdueIncomingIsExactlyTheDueMarks(t *testing.T) {
	b, _ := freshBase(t)
	b.Incoming = []incoming{{ID: "past", ArriveUnix: t0 + 50}, {ID: "now", ArriveUnix: t0 + 100}, {ID: "future", ArriveUnix: t0 + 101}}
	var ids []string
	for _, in := range overdueIncoming(b, at(100)) {
		ids = append(ids, in.ID)
	}
	if !reflect.DeepEqual(ids, []string{"past", "now"}) {
		t.Fatalf("overdue = %v, want the marks due at or before now, and not the one a second ahead", ids)
	}
}

func TestAnAttackMarkHasACauseOnlyWhileItsAttackIsMarching(t *testing.T) {
	att, _, _ := duel(t)
	mk := func(id, kind, phase string) base {
		x := att
		x.Expeditions = []expedition{{ID: id, Kind: kind, Phase: phase}}
		return x
	}
	cases := []struct {
		name string
		b    base
		want bool
	}{
		{"a marching attack", mk("e", expAttack, phaseMarching), true},
		{"it has landed and is on its way home", mk("e", expAttack, phaseReturning), false},
		{"a gathering march with the same ID is not an attack", mk("e", expGather, phaseMarching), false},
		{"another expedition", mk("other", expAttack, phaseMarching), false},
		{"the attacker has no expeditions", func() base { x := att; x.Expeditions = nil; return x }(), false},
	}
	for _, c := range cases {
		if got := attackStillPending(c.b, "e"); got != c.want {
			t.Errorf("%s: pending = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDefenderSideChangesBumpTheRevision(t *testing.T) {
	att, def, rules := duel(t)
	_, hit, _, err := attack(att, def, "att", attackRequest{RequestID: "a1", TargetUserID: "def", Units: 5}, at(0), rules)
	if err != nil || hit.Revision != def.Revision+1 {
		t.Fatalf("an incoming attack must bump the defender's revision: %d vs %d (err %v)", hit.Revision, def.Revision, err)
	}
	members, target, rules := rallyScene(t)
	_, rhit, _, err := newRally(members["A"], target, "A", launchRallyRequest{RequestID: "r", TargetUserID: "T", Units: 5}, at(0), rules)
	if err != nil || rhit.Revision != target.Revision+1 {
		t.Fatalf("an incoming rally must bump the target's revision: %d vs %d (err %v)", rhit.Revision, target.Revision, err)
	}
}

func TestValidUserID(t *testing.T) {
	for in, want := range map[string]bool{
		"00000000-0000-0000-0000-000000000000":  true,
		"1b9d6bcd-bbfd-4b2d-9b5d-ab8dfbbd4bed":  true,
		"1B9D6BCD-BBFD-4B2D-9B5D-AB8DFBBD4BED":  true,
		"":                                      false,
		"not-a-uuid":                            false,
		"1b9d6bcd-bbfd-4b2d-9b5d-ab8dfbbd4be":   false, // one short
		"1b9d6bcd-bbfd-4b2d-9b5d-ab8dfbbd4bedd": false, // one long
		"1b9d6bcdxbbfd-4b2d-9b5d-ab8dfbbd4bed":  false, // a dash replaced
		"1b9d6bcd-bbfd-4b2d-9b5d-ab8dfbbd4bez":  false, // not hex
		"1b9d6bcd-bbfd-4b2d-9b5d-ab8dfbbd4be\n": false,
	} {
		if got := validUserID(in); got != want {
			t.Errorf("validUserID(%q) = %v, want %v", in, got, want)
		}
	}
}
