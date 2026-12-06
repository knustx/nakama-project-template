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
		rarityCommon:    {Weight: 600, MaxLevel: 20, MaxStars: 3, DuplicateShards: 10, PowerPct: 100},
		rarityRare:      {Weight: 300, MaxLevel: 30, MaxStars: 4, DuplicateShards: 20, PowerPct: 130},
		rarityEpic:      {Weight: 80, MaxLevel: 40, MaxStars: 5, DuplicateShards: 40, PowerPct: 170},
		rarityLegendary: {Weight: 20, MaxLevel: 50, MaxStars: 5, DuplicateShards: 80, PowerPct: 220},
	}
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
		{ID: "ice_giant", Name: "Ice Giant", Type: enemyGiant, Tier: 3, Attack: 160, Defense: 100, Health: 1100, Loot: map[string]int64{resourceFood: 150 * unit, resourceWood: 100 * unit}},
		{ID: "raider_chief", Name: "Raider Chief", Type: enemyRaider, Tier: 3, Attack: 150, Defense: 90, Health: 1000, Loot: map[string]int64{resourceWood: 160 * unit, resourceFood: 80 * unit}},
	}
}
