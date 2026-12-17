package servers

import (
	"context"
	"testing"

	"dylaris-core/models"
	"dylaris-core/store"
)

// syncStartStore has no RCON to stamp; every other read panics.
type syncStartStore struct {
	store.Store
	cleared bool
}

func (f *syncStartStore) GetServerRconConfig(int) (bool, int, string, error) {
	return false, 0, "", nil
}
func (f *syncStartStore) GetVoicePort(int) (*store.VoicePort, error) { return nil, nil }
func (f *syncStartStore) ListServerPorts(int) ([]store.ServerPort, error) {
	return nil, context.Canceled
}
func (f *syncStartStore) SetServerRconNeedsRestart(int, bool) error {
	f.cleared = true
	return nil
}

// A restart that went out without waiting has booted on the old files, so a
// late sync must not call the RCON change live.
func TestSyncForStartLeavesTheRestartFlagOnceTheRestartIsOut(t *testing.T) {
	for _, late := range []bool{false, true} {
		st := &syncStartStore{}
		ctx, cancel := context.WithCancel(context.Background())
		if late {
			cancel()
		}
		(&ServerHandler{d: testDeps(Deps{Store: st})}).SyncForStart(ctx, &models.Server{ID: 1, ActiveSubServer: "main"})
		cancel()
		if st.cleared == late {
			t.Errorf("late=%v: flag cleared=%v", late, st.cleared)
		}
	}
}
