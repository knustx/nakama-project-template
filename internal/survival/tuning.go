package survival

// Placeholder names. A title replaces these with the game document's Vocabulary.
const (
	resourceFood = "food"
	resourceWood = "wood"

	buildingFarm  = "farm"
	buildingMill  = "mill"
	buildingStore = "store"

	unitTrooper = "trooper"
)

// buildingRule is the tuning for one kind of building.
type buildingRule struct {
	Cost         map[string]int64 `json:"cost"`          // milli-units
	BuildSeconds int64            `json:"build_seconds"` // time to complete
	Produces     map[string]int64 `json:"produces"`      // milli-units per hour, per building
	CapBonus     map[string]int64 `json:"cap_bonus"`     // storage added per building, per resource
}

// tuning is every number the rules read. Pass it in, so a test can use its own.
type tuning struct {
	RuleRevision        int
	Resources           []string // order is the processing order, so results never depend on map order
	Buildings           map[string]buildingRule
	BaseCap             int64 // storage cap per resource before any building adds to it
	UpkeepResource      string
	UpkeepPerWorker     int64 // milli-units per hour each worker consumes
	QueueSlots          int
	CancelRefundPercent int64
	StartBalances       map[string]int64
	StartWorkers        int64
	StartBuildings      map[string]int64

	// Units and training.
	TrainCost           map[string]int64 // milli-units per unit
	TrainSecondsPerUnit int64
	MaxTrainBatch       int64
	StartUnits          int64

	// Expeditions on the shared map. Tiles are a MapSize x MapSize grid from (0,0).
	MapSize             int
	MarchSecondsPerTile int64 // distance is x + y from the base at the origin
	CarryPerUnit        int64 // milli-units of cargo each unit carries
	TileStock           int64 // milli-units a tile starts with
	MaxExpeditions      int

	// Heroes: recruited by a weighted draw, levelled with resources, starred with the
	// shards a duplicate gives.
	RarityOrder    []string // rarest last
	Rarities       map[string]rarityRule
	Classes        map[string]classRule
	Heroes         []heroDef
	RecruitCost    map[string]int64
	PityThreshold  int              // after this many recruits without PityMinRarity or better, the next one is guaranteed
	PityMinRarity  string           // the rarity a pity recruit is at least
	LevelCost      map[string]int64 // per level the hero already has
	StarShardBase  int64            // shards for the next star = base x (stars + 1)
	LevelGrowthPct int64            // stat growth per level above 1, in percent of base
	StarBonusPct   int64            // stat bonus per star, in percent of base

	// Fighting. Enemies guard tiles by distance: the tier rises every GuardianTierStep
	// tiles beyond GuardianMinDistance.
	UnitAttack             int64
	UnitDefense            int64
	UnitHealth             int64
	RollSpreadPct          int64 // the fight's random swing on the party's power, plus or minus
	WoundedPct             int64 // share of casualties that are wounded (healable) rather than dead
	HeroWoundSeconds       int64 // how long a defeated hero is out
	Enemies                []enemyDef
	GuardianMinDistance    int
	GuardianTierStep       int
	GuardianRespawnSeconds int64 // how long a beaten guardian leaves its tile open

	// Attacks between players. A new base is shielded for StartProtectionSeconds, and a base
	// that has been raided is shielded for HitProtectionSeconds. Attacking breaks the
	// attacker's own shield. A raid takes LootPct of each resource above what the vault
	// protects, up to what the survivors can carry.
	StartProtectionSeconds int64
	HitProtectionSeconds   int64
	LootPct                int64
	VaultProtected         map[string]int64 // milli-units per resource that cannot be looted

	// Alliances. A member's role: 0 leader, 1 admin, 2 member. AllianceRoleLimit says, for each
	// action, the highest role allowed to do it.
	RallyWindowSeconds int64 // how long a rally stays open for members to join
	RallyBaseMembers   int   // members a rally can hold; each alliance level above 1 adds one
	AllianceCreateCost map[string]int64
	AllianceMaxMembers int
	// AllianceRejoinCooldownSeconds is how long a removed player is barred from rejoining.
	AllianceRejoinCooldownSeconds int64
	// AllianceTrustSeconds is how long a member must have belonged before they are shown their
	// allies' bases and marches. Without it, anyone could join an open alliance, look at every
	// ally's positions, and leave: scouting with one call. Zero shows allies at once.
	AllianceTrustSeconds int64
	AllianceRoleLimit    map[string]int
	AllianceProjects     []projectDef

	// Interactive encounters: the live fight's rounds, and how long a player has to finish it
	// before the result is decided for them. A round's damage swings by RollSpreadPct.
	EncounterWindowSeconds int64
	BattleMaxRounds        int

	// The shared map as other players see it. The map is cut into square regions of
	// RegionSize tiles, which clients read and watch one at a time. A player sees another's
	// base or march only within VisibilityRadius tiles of their own base, and always sees their
	// own and their alliance's.
	RegionSize       int
	VisibilityRadius int

	// World events: a repeating calendar. Each rule is active for DurationSeconds from every
	// OffsetSeconds + n x PeriodSeconds. While one is active it adds ProductionPct to every
	// resource's production and UpkeepPct to upkeep. A rule with a WaveEnemyID also sends that
	// enemy against every base that is not shielded, at each start.
	Events []eventRule

	// Healing wounded units.
	HealCost           map[string]int64 // milli-units per unit
	HealSecondsPerUnit int64
	MaxHealBatch       int64
}

// baseTuning returns the template's placeholder numbers. Code asks for the tuning in force
// through defaultTuning, which is this unless a profile (profiles.go) has been selected.
func baseTuning() tuning {
	const unit = 1000
	return tuning{
		RuleRevision: 1,
		Resources:    []string{resourceFood, resourceWood},
		Buildings: map[string]buildingRule{
			buildingFarm:  {Cost: map[string]int64{resourceWood: 50 * unit}, BuildSeconds: 60, Produces: map[string]int64{resourceFood: 60 * unit}},
			buildingMill:  {Cost: map[string]int64{resourceWood: 40 * unit}, BuildSeconds: 45, Produces: map[string]int64{resourceWood: 60 * unit}},
			buildingStore: {Cost: map[string]int64{resourceWood: 80 * unit}, BuildSeconds: 90, CapBonus: map[string]int64{resourceFood: 300 * unit, resourceWood: 300 * unit}},
		},
		BaseCap:             300 * unit,
		UpkeepResource:      resourceFood,
		UpkeepPerWorker:     20 * unit,
		QueueSlots:          2,
		CancelRefundPercent: 100,
		StartBalances:       map[string]int64{resourceFood: 100 * unit, resourceWood: 100 * unit},
		StartWorkers:        2,
		StartBuildings:      map[string]int64{buildingFarm: 1, buildingMill: 1},
		TrainCost:           map[string]int64{resourceFood: 20 * unit},
		TrainSecondsPerUnit: 10,
		MaxTrainBatch:       20,
		StartUnits:          5,
		MapSize:             10,
		MarchSecondsPerTile: 6,
		CarryPerUnit:        10 * unit,
		TileStock:           500 * unit,
		MaxExpeditions:      2,

		RarityOrder:    defaultRarityOrder(),
		Rarities:       defaultRarities(),
		Classes:        defaultClasses(),
		Heroes:         defaultHeroes(),
		RecruitCost:    map[string]int64{resourceFood: 100 * unit, resourceWood: 100 * unit},
		PityThreshold:  10,
		PityMinRarity:  rarityEpic,
		LevelCost:      map[string]int64{resourceWood: 20 * unit},
		StarShardBase:  10,
		LevelGrowthPct: 8,
		StarBonusPct:   15,

		UnitAttack:             10,
		UnitDefense:            5,
		UnitHealth:             50,
		RollSpreadPct:          15,
		WoundedPct:             70,
		HeroWoundSeconds:       600,
		Enemies:                defaultEnemies(),
		GuardianMinDistance:    4,
		GuardianTierStep:       4,
		GuardianRespawnSeconds: 1800,

		StartProtectionSeconds: 72 * 3600,
		HitProtectionSeconds:   8 * 3600,
		LootPct:                20,
		VaultProtected:         map[string]int64{resourceFood: 100 * unit, resourceWood: 100 * unit},

		RallyWindowSeconds:            600,
		RallyBaseMembers:              3,
		AllianceCreateCost:            map[string]int64{resourceWood: 200 * unit},
		AllianceMaxMembers:            30,
		AllianceRejoinCooldownSeconds: 24 * 3600,
		AllianceTrustSeconds:          12 * 3600,
		AllianceRoleLimit: map[string]int{
			actContribute: roleMember, actStartProject: roleAdmin, actKick: roleAdmin,
			actPromote: roleLeader, actTransfer: roleLeader, actLaunchRally: roleAdmin, actJoinRally: roleMember,
		},
		AllianceProjects: defaultProjects(),

		EncounterWindowSeconds: 300,
		BattleMaxRounds:        12,

		RegionSize:       5,
		VisibilityRadius: 6,

		Events: defaultEvents(),

		HealCost:           map[string]int64{resourceFood: 10 * unit},
		HealSecondsPerUnit: 5,
		MaxHealBatch:       20,
	}
}
