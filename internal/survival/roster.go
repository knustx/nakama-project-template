package survival

// The roster: the heroes a player can recruit and the enemies they can meet. Every
// name and number here is a PLACEHOLDER for a title to replace, and belongs in the game
// document's Vocabulary and Tuning sections. The shapes (rarity, class, tier, type) are
// the genre's; the entries are not.

// Rarities, from most common to rarest. The order is significant: it ranks them.
const (
	rarityCommon    = "common"
	rarityRare      = "rare"
	rarityEpic      = "epic"
	rarityLegendary = "legendary"
)

// Hero classes (types). Each gives its hero one kind of advantage.
const (
	classVanguard = "vanguard" // stronger party in a fight
	classRanger   = "ranger"   // carries more from a tile
	classMedic    = "medic"    // fewer casualties
)

// Enemy types ("bad guy" kinds). A type is flavour for a title's art and rules; the
// numbers that matter are in the enemyDef.
const (
	enemyBeast  = "beast"
	enemyRaider = "raider"
	enemyGiant  = "giant"
)

// rarityRule is what a rarity means.
type rarityRule struct {
	Weight          int64 // relative chance when recruiting
	MaxLevel        int
	MaxStars        int
	DuplicateShards int64 // shards gained when a recruit duplicates an owned hero
	UnlockShards    int64 // shards that unlock a hero not yet owned; zero: recruit only
	PowerPct        int64 // multiplier on the hero's base stats, in percent
}

// classRule is what a class means. Percentages are of the thing they modify.
type classRule struct {
	PowerBonusPct        int64 // added to the party's power in a fight
	GatherBonusPct       int64 // added to the party's carrying capacity
	CasualtyReductionPct int64 // removed from the party's casualties
}

// heroDef is a hero a player can recruit. Stats are at level 1, zero stars, and
// before the rarity multiplier.
type heroDef struct {
	ID      string
	Name    string
	Class   string
	Rarity  string
	Attack  int64
	Defense int64
	Health  int64
}

// enemyDef is something a party can fight. Tier is its difficulty band. Loot is what
// a party takes from it on a win, in milli-units.
type enemyDef struct {
	ID      string
	Name    string
	Type    string
	Tier    int
	Attack  int64
	Defense int64
	Health  int64
	Loot    map[string]int64
}

func defaultRarityOrder() []string {
	return []string{rarityCommon, rarityRare, rarityEpic, rarityLegendary}
}

func defaultRarities() map[string]rarityRule {
	return map[string]rarityRule{
		rarityCommon:    {Weight: 600, MaxLevel: 20, MaxStars: 3, DuplicateShards: 10, UnlockShards: 20, PowerPct: 100},
		rarityRare:      {Weight: 300, MaxLevel: 30, MaxStars: 4, DuplicateShards: 20, UnlockShards: 40, PowerPct: 130},
		rarityEpic:      {Weight: 80, MaxLevel: 40, MaxStars: 5, DuplicateShards: 40, UnlockShards: 80, PowerPct: 170},
		rarityLegendary: {Weight: 20, MaxLevel: 50, MaxStars: 5, DuplicateShards: 80, UnlockShards: 160, PowerPct: 220},
	}
}

// defaultItems is the item table besides heroes' shards: a wildcard shard for each rarity, and
// a placeholder premium currency.
func defaultItems() []itemDef {
	items := []itemDef{{ID: itemGem, Kind: itemPlain}}
	for _, rarity := range defaultRarityOrder() {
		items = append(items, itemDef{ID: wildShardPrefix + rarity, Kind: itemWildShard, Rarity: rarity})
	}
	return items
}

func defaultClasses() map[string]classRule {
	return map[string]classRule{
		classVanguard: {PowerBonusPct: 10},
		classRanger:   {GatherBonusPct: 20},
		classMedic:    {CasualtyReductionPct: 30},
	}
}

func defaultHeroes() []heroDef {
	return []heroDef{
		{ID: "trapper", Name: "Trapper", Class: classRanger, Rarity: rarityCommon, Attack: 40, Defense: 20, Health: 200},
		{ID: "guard", Name: "Guard", Class: classVanguard, Rarity: rarityCommon, Attack: 35, Defense: 40, Health: 260},
		{ID: "orderly", Name: "Orderly", Class: classMedic, Rarity: rarityCommon, Attack: 20, Defense: 25, Health: 220},
		{ID: "tracker", Name: "Tracker", Class: classRanger, Rarity: rarityRare, Attack: 60, Defense: 30, Health: 280},
		{ID: "sentinel", Name: "Sentinel", Class: classVanguard, Rarity: rarityRare, Attack: 55, Defense: 55, Health: 340},
		{ID: "surgeon", Name: "Field Surgeon", Class: classMedic, Rarity: rarityEpic, Attack: 50, Defense: 45, Health: 360},
		{ID: "pathfinder", Name: "Pathfinder", Class: classRanger, Rarity: rarityEpic, Attack: 85, Defense: 45, Health: 380},
		{ID: "warlord", Name: "Warlord", Class: classVanguard, Rarity: rarityLegendary, Attack: 140, Defense: 90, Health: 600},
	}
}

func defaultEnemies() []enemyDef {
	const unit = 1000
	return []enemyDef{
		{ID: "wolf_pack", Name: "Wolf Pack", Type: enemyBeast, Tier: 1, Attack: 30, Defense: 15, Health: 150, Loot: map[string]int64{resourceFood: 20 * unit}},
		{ID: "scavengers", Name: "Scavengers", Type: enemyRaider, Tier: 1, Attack: 35, Defense: 20, Health: 170, Loot: map[string]int64{resourceWood: 25 * unit}},
		{ID: "bear", Name: "Great Bear", Type: enemyBeast, Tier: 2, Attack: 70, Defense: 40, Health: 400, Loot: map[string]int64{resourceFood: 60 * unit}},
		{ID: "bandits", Name: "Bandit Squad", Type: enemyRaider, Tier: 2, Attack: 80, Defense: 45, Health: 450, Loot: map[string]int64{resourceWood: 70 * unit}},
		{ID: "ice_giant", Name: "Ice Giant", Type: enemyGiant, Tier: 3, Attack: 160, Defense: 100, Health: 1100, Loot: map[string]int64{resourceFood: 150 * unit, resourceWood: 100 * unit, resourceStone: 60 * unit}},
		{ID: "raider_chief", Name: "Raider Chief", Type: enemyRaider, Tier: 3, Attack: 150, Defense: 90, Health: 1000, Loot: map[string]int64{resourceWood: 160 * unit, resourceFood: 80 * unit, resourceMetal: 40 * unit}},
	}
}

// defaultStages is a placeholder exploration path of 30 stages. The first is within reach of a
// new base; each is 15% stronger than the one before. Stages 11 to 20 need headquarters level 2,
// and 21 to 30 level 3. Every stage pays food and wood that grow with it; every fifth adds stone,
// metal, and common wildcard shards; every tenth adds gems and a legendary hero's shards, the
// way a story chapter's end would. A title replaces the whole table with its own.
func defaultStages() []stageDef {
	const unit = 1000
	stages := make([]stageDef, 0, 30)
	power := int64(300)
	for n := int64(1); n <= 30; n++ {
		s := stageDef{
			Power:  power,
			Reward: reward{Resources: map[string]int64{resourceFood: 20 * unit * n, resourceWood: 20 * unit * n}},
		}
		if hq := 1 + (n-1)/10; hq > 1 {
			s.Requires = []requirement{{Building: headquarters, Level: hq}}
		}
		if n%5 == 0 {
			s.Reward.Resources[resourceStone] = 10 * unit * n
			s.Reward.Resources[resourceMetal] = 5 * unit * n
			s.Reward.Items = map[string]int64{wildShardPrefix + rarityCommon: 5}
		}
		if n%10 == 0 {
			s.Reward.Items[itemGem] = 10
			s.Reward.Items[heroShardID("warlord")] = 10
		}
		stages = append(stages, s)
		power = power * 115 / 100
	}
	return stages
}

// defaultMissionTypes is a placeholder mission board: four types with five tower levels each.
// Beasts (a march) and caches open with the tower; survivors at tower level 2; a hero's journey,
// fought by the hero alone, at level 3. Each level is stronger and pays more. A title replaces
// the whole table with its own.
func defaultMissionTypes() []missionType {
	const unit = 1000
	levels := func(power, growthPct int64, rewards func(n int64) []reward) []missionLevel {
		out := make([]missionLevel, 0, 5)
		for n := int64(1); n <= 5; n++ {
			out = append(out, missionLevel{Power: power, Rewards: rewards(n)})
			power = power * (100 + growthPct) / 100
		}
		return out
	}
	tower := func(level int64) []requirement { return []requirement{{Building: missionTower, Level: level}} }
	return []missionType{
		{
			ID: missionBeast, Requires: tower(1), Weight: 40, March: true,
			Levels: levels(500, 30, func(n int64) []reward {
				return []reward{
					{Resources: map[string]int64{resourceFood: 100 * unit * n, resourceWood: 100 * unit * n}},
					{Resources: map[string]int64{resourceStone: 60 * unit * n, resourceMetal: 30 * unit * n}},
					{Items: map[string]int64{wildShardPrefix + rarityCommon: 2 * n}},
				}
			}),
		},
		{
			ID: missionCache, Requires: tower(1), Weight: 30,
			Levels: levels(300, 30, func(n int64) []reward {
				return []reward{
					{Resources: map[string]int64{resourceFood: 150 * unit * n}},
					{Resources: map[string]int64{resourceWood: 150 * unit * n}},
					{Resources: map[string]int64{resourceStone: 80 * unit * n}},
				}
			}),
		},
		{
			ID: missionSurvivors, Requires: tower(2), Weight: 20,
			Levels: levels(600, 30, func(int64) []reward { return []reward{{Workers: 1}} }),
		},
		{
			ID: missionJourney, Requires: tower(3), Weight: 10, HeroOnly: true,
			Levels: levels(350, 25, func(n int64) []reward {
				var out []reward
				for _, h := range defaultHeroes() {
					out = append(out, reward{Items: map[string]int64{heroShardID(h.ID): 5 * n}})
				}
				return out
			}),
		},
	}
}
