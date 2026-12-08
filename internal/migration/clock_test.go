package migration

import "time"

// migrationTestClock keeps migration tests independent of testkit, whose
// restart harness imports internal/server and would create an import cycle
// through the admin migration API.
type migrationTestClock struct {
	now time.Time
}

func newMigrationTestClock(start time.Time) *migrationTestClock {
	return &migrationTestClock{now: start}
}

func (c *migrationTestClock) Now() time.Time { return c.now }
