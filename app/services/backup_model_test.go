package services

import (
	"testing"
	"time"
)

func TestNextBackupRun(t *testing.T) {
	now := time.Date(2026, 11, 28, 14, 30, 0, 0, time.UTC)
	cases := []struct {
		s    BackupSchedule
		want string
	}{
		{BackupSchedule{Frequency: "daily", Hour: 3}, "2026-11-29 03:00"},
		{BackupSchedule{Frequency: "daily", Hour: 15, Minute: 5}, "2026-11-28 15:05"},
		{BackupSchedule{Frequency: "hourly", EveryHours: 6, Minute: 10}, "2026-11-28 18:10"},
		{BackupSchedule{Frequency: "hourly", EveryHours: 1, Minute: 45}, "2026-11-28 14:45"},
		{BackupSchedule{Frequency: "weekly", Weekday: 0, Hour: 2}, "2026-11-29 02:00"},
		{BackupSchedule{Frequency: "monthly", MonthDay: 1, Hour: 4}, "2026-12-01 04:00"},
	}
	for _, c := range cases {
		got := nextBackupRun(c.s, now).Format("2006-01-02 15:04")
		if got != c.want {
			t.Errorf("%+v: got %s want %s", c.s, got, c.want)
		}
	}
	if !nextBackupRun(BackupSchedule{Frequency: "manual"}, now).IsZero() {
		t.Error("manual jobs must not be scheduled")
	}
}

func TestCleanRelPaths(t *testing.T) {
	got := cleanRelPaths([]string{"domains/a.com", "../etc", "/private/", " "})
	// "../etc" is cleaned against the home root, so it can only ever mean <home>/etc.
	if len(got) != 3 || got[0] != "domains/a.com" || got[1] != "etc" || got[2] != "private" {
		t.Fatalf("got %v", got)
	}
	if cleanRelPaths([]string{"/"}) != nil {
		t.Fatal("root path should mean the whole home")
	}
}

func TestDovecotVersion(t *testing.T) {
	for v, want := range map[string]bool{"2.4.2 (0962ed2104)": true, "2.3.21 (47349e2482)": false, "2.3.16": false, "3.0.0": true, "": false} {
		if got := dovecotVersionAtLeast24(v); got != want {
			t.Errorf("%q: got %v", v, got)
		}
	}
}
