package database

import (
	"testing"
	"time"

	"dylaris-core/models"
)

// The scheduler writes the next slot from the copy of the job its tick listed.
// The write must not undo an edit made since, and no next slot is NULL, not the
// zero time, which would be due forever.
func TestIntegrationBackupScheduleWriteKeepsAnEdit(t *testing.T) {
	_, st := integrationDB(t)
	f := newFixture(t, st)
	planned := time.Now().Add(-time.Minute)
	next := time.Now().Add(time.Hour).Truncate(time.Second)
	for _, write := range []struct {
		name string
		do   func(job *models.BackupJob, next *time.Time) error
	}{
		{"scheduled", func(j *models.BackupJob, n *time.Time) error { return st.SetBackupJobScheduled(j, time.Now(), n) }},
		{"skipped", func(j *models.BackupJob, n *time.Time) error {
			return st.SetBackupJobSkipped(j, time.Now(), "allowance", n)
		}},
	} {
		for _, tc := range []struct {
			name string
			edit func(j *models.BackupJob)
			next *time.Time
			want *time.Time
		}{
			{"unchanged job takes the next slot", nil, &next, &next},
			{"no next slot is NULL", nil, nil, nil},
			{"switched to manual stays unarmed", func(j *models.BackupJob) { j.Schedule, j.NextRunAt = "manual", nil }, &next, nil},
			{"queued again stays queued", func(j *models.BackupJob) { j.NextRunAt = &planned }, &next, &planned},
		} {
			t.Run(write.name+"/"+tc.name, func(t *testing.T) {
				at := time.Now().Add(-2 * time.Minute) // nanoseconds on purpose: the column keeps microseconds
				id, err := st.CreateBackupJob(&models.BackupJob{ServerID: f.server.ID, Name: uniqueName("j_"), Schedule: "every 1h", RetentionCount: 3, Enabled: true, NextRunAt: &at})
				if err != nil {
					t.Fatal(err)
				}
				listed, err := st.GetBackupJob(id)
				if err != nil {
					t.Fatal(err)
				}
				if tc.edit != nil {
					edited := *listed
					tc.edit(&edited)
					if err := st.UpdateBackupJob(&edited); err != nil {
						t.Fatal(err)
					}
				}
				if err := write.do(listed, tc.next); err != nil {
					t.Fatal(err)
				}
				got, err := st.GetBackupJob(id)
				if err != nil {
					t.Fatal(err)
				}
				if (got.NextRunAt == nil) != (tc.want == nil) || (tc.want != nil && got.NextRunAt.Sub(*tc.want).Abs() > time.Millisecond) {
					t.Errorf("next_run_at = %v, want %v", got.NextRunAt, tc.want)
				}
				if got.LastRunAt == nil && got.LastSkipAt == nil {
					t.Error("the run or skip was not recorded")
				}
			})
		}
	}
}

// A platform backup queues a server's further jobs for the scheduler.
func TestIntegrationQueueBackupJob(t *testing.T) {
	_, st := integrationDB(t)
	f := newFixture(t, st)
	now := time.Now().Truncate(time.Second)
	later, earlier := now.Add(time.Hour), now.Add(-time.Minute)
	for _, tc := range []struct {
		name    string
		planned *time.Time
		want    time.Time
	}{
		{"manual", nil, now},
		{"planned later", &later, now},
		{"already due", &earlier, earlier},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, err := st.CreateBackupJob(&models.BackupJob{ServerID: f.server.ID, Name: uniqueName("j_"), Schedule: "manual", RetentionCount: 3, Enabled: true, NextRunAt: tc.planned})
			if err != nil {
				t.Fatal(err)
			}
			if err := st.QueueBackupJob(id, now); err != nil {
				t.Fatal(err)
			}
			got, err := st.GetBackupJob(id)
			if err != nil {
				t.Fatal(err)
			}
			if got.NextRunAt == nil || !got.NextRunAt.Equal(tc.want) {
				t.Errorf("next_run_at = %v, want %v", got.NextRunAt, tc.want)
			}
		})
	}
}
