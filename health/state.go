package health

import (
	"path/filepath"

	"musebridge/shared"
)

// HealthState is the durable watchdog state in
// <bridge>/health-state.json: the low-RAM alert latch and the last
// monthly backup-test run. A separate small file — state.json is
// the bridge's shared brain and its schema is owned by the runner.
type HealthState struct {
	// RAMLow is true while MemAvailable is under RAMLowMB; it
	// re-arms (false) once memory recovers past RAMRecoverMB.
	RAMLow bool `json:"ram_low"`
	// LastRAMAlert is the unix time of the last low-RAM alert.
	LastRAMAlert int64 `json:"last_ram_alert"`
	// LastBackupTest is the unix time of the last monthly
	// dry-run restore test (0 = never).
	LastBackupTest int64 `json:"last_backup_test"`
	// LastBackupTestOK is the result of that run.
	LastBackupTestOK bool `json:"last_backup_test_ok"`
	// LastBackupTestText is the one-line summary of that run.
	LastBackupTestText string `json:"last_backup_test_text"`
	// DiskLow is true while free disk is under DiskLowMB; it
	// re-arms (false) once free space recovers past
	// DiskRecoverMB (v0.6.20).
	DiskLow bool `json:"disk_low"`
	// LastDiskAlert is the unix time of the last low-disk alert.
	LastDiskAlert int64 `json:"last_disk_alert"`
	// NightlyBackupDay is the Tehran date (YYYY-MM-DD) the last
	// nightly backup was actually delivered (v0.6.22): the
	// stamp is written on send, not on queue — a queued file
	// that never lands must retry the next night instead of
	// being marked done.
	NightlyBackupDay string `json:"nightly_backup_day"`
	// NightlyBackupFails counts failed delivery attempts of the
	// current night's backup (parked sends); at
	// maxNightlyBackupFails the failure alert fires once.
	NightlyBackupFails int `json:"nightly_backup_fails"`
	// NightlyBackupAlerted is true once this night's failure
	// alert has been sent, so the hourly tick does not repeat it.
	NightlyBackupAlerted bool `json:"nightly_backup_alerted"`
	// LastDigest23Day is the Tehran date the 23:00 auto digest
	// was last sent (v0.6.22), guarding against a second send
	// after a restart inside the same hour.
	LastDigest23Day string `json:"last_digest23_day"`
}

// StatePath is the health-state file for a bridge dir.
func StatePath(dir string) string {
	return filepath.Join(dir, "health-state.json")
}

// LoadState reads the health state; a missing or corrupt file
// yields a zero state, never an error (the watchdog must not die
// on its own bookkeeping).
func LoadState(dir string) HealthState {
	var st HealthState
	shared.LoadJSON(StatePath(dir), &st)
	return st
}

// SaveState persists the health state atomically.
func SaveState(dir string, st HealthState) error {
	return shared.SaveJSON(StatePath(dir), st)
}
