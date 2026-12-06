package survival

// A requirement gates content on how far a base has grown: a building at a level. Exploration
// stages use it, and so does anything else that opens up as the base grows (mission types, for
// example). A building's level is its count in base.Buildings.
type requirement struct {
	Building string `json:"building"`
	Level    int64  `json:"level"`
}

// meets reports whether the base satisfies every requirement. No requirements are always met.
func meets(b base, reqs []requirement) bool {
	for _, r := range reqs {
		if b.Buildings[r.Building] < r.Level {
			return false
		}
	}
	return true
}
