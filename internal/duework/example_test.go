package duework_test

import (
	"fmt"
	"time"

	"github.com/knustx/nakama-project-template/internal/duework"
)

// An item's ID is built from its kind and what it is about, so scheduling the same thing
// twice names the same record.
func ExampleID() {
	fmt.Println(duework.ID("deposit_mature", "user-id", "r1"))
	// Output:
	// deposit_mature:user-id:r1
}

// Schedule returns a write, not a commit. Put it in the same StorageWrite or MultiUpdate as
// the change that creates the obligation, so both exist or neither does.
func ExampleSchedule() {
	now := time.Unix(1_000, 0)
	w, _ := duework.Schedule("deposit_mature", []string{"user-id", "r1"}, now.Add(time.Hour), now.UnixNano(),
		map[string]string{"user_id": "user-id", "deposit_id": "r1"})
	fmt.Println(w.Collection, w.Key, w.Version, w.PermissionRead, w.PermissionWrite)
	// Output:
	// due_work deposit_mature:user-id:r1 * 0 0
}
