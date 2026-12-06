package survival

import "fmt"

// Tuning profiles. A game normally runs on one table of numbers, but verifying the multi-player
// features against a running server at those numbers would mean waiting days: a new base is
// shielded for 72 hours, an alliance costs more than a new base has, and a rally's join window is
// ten minutes. A profile is a named table selected once at startup, from the SURVIVAL_TUNING
// runtime environment variable, so the same server can be run with short timers and generous
// starts for a smoke test without touching the shipped numbers.

// activeProfile builds the tuning in force. It is set once, by UseProfile during InitModule,
// before any handler or the worker runs, and only read afterwards.
var activeProfile = baseTuning

// defaultTuning returns the tuning in force. Everything that needs the rules calls it.
func defaultTuning() tuning { return activeProfile() }

// ProfileSmoke is the profile for verifying the game against a running server.
const ProfileSmoke = "smoke"

// UseProfile selects the tuning profile. An empty name or "default" is the shipped numbers. It
// also points the current tuning revision at the profile, so in-flight work resolves under it.
// Call it once, from InitModule, before Register.
func UseProfile(name string) error {
	switch name {
	case "", "default":
		activeProfile = baseTuning
	case ProfileSmoke:
		activeProfile = smokeTuning
	default:
		return fmt.Errorf("unknown survival tuning profile %q", name)
	}
	tuningHistory[currentRevision] = activeProfile
	return nil
}

// smokeTuning is the shipped numbers with short timers, no starting shield, and plenty to spend,
// so every feature can be reached in a minute: attacks need no waiting for a shield to end,
// an alliance can be founded at once and its trust period is a few seconds, a rally and an interactive fight close in seconds, and
// marches take a second a tile. Nothing here is a recommendation for a real game.
func smokeTuning() tuning {
	const unit = 1000
	t := baseTuning()
	t.BaseCap = 2000 * unit
	t.StartBalances = map[string]int64{}
	for _, res := range t.Resources {
		t.StartBalances[res] = 1500 * unit
	}
	t.StartUnits = 30
	t.StartProtectionSeconds = 0
	t.HitProtectionSeconds = 5
	t.MarchSecondsPerTile = 1
	t.TrainSecondsPerUnit = 1
	t.HealSecondsPerUnit = 1
	t.GuardianRespawnSeconds = 30
	t.HeroWoundSeconds = 15
	t.RallyWindowSeconds = 20
	t.EncounterWindowSeconds = 40
	t.AllianceRejoinCooldownSeconds = 30
	t.AllianceTrustSeconds = 6 // long enough to see the delay, short enough to wait out
	t.MissionRefillSeconds = 30
	t.MissionExpireSeconds = 300

	// The tower builds in seconds, and the path's tenth stage leads straight to an unlock and a
	// wildcard star: it pays the legendary hero's 10 shards, a legendary unlocks for 5, and
	// stage 10 also pays 5 legendary wildcards, so the next star (10) needs them.
	tower := t.Buildings[missionTower]
	tower.BuildSeconds = 2
	t.Buildings[missionTower] = tower
	legendary := t.Rarities[rarityLegendary]
	legendary.UnlockShards = 5
	t.Rarities[rarityLegendary] = legendary
	t.Stages[9].Reward.Items[wildShardPrefix+rarityLegendary] = 5
	return t
}
