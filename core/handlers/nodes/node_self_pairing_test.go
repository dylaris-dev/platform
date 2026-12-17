package nodes

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dylaris-core/models"
	"dylaris-pkg/nodeauth"

	"github.com/gorilla/mux"
)

// pairingStore adds what the owner's reset and admit touch.
type pairingStore struct {
	selfNodeStore
	attempt    *models.NodeJoinAttempt
	resetLogin int
	rejected   int
	liveKey    string // hex, as the store keeps it
	oldKey     string // the one an operator or a reset rejected
	armedFor   string
}

func (f *pairingStore) GetNodePublicKeys(int) (string, string, error) {
	return f.liveKey, f.oldKey, nil
}
func (f *pairingStore) ResetNodeLogin(id int) error { f.resetLogin = id; return nil }
func (f *pairingStore) RejectNodePublicKey(id int) (bool, error) {
	f.rejected = id
	return true, nil
}
func (f *pairingStore) GetNodeJoinAttempt(string) (*models.NodeJoinAttempt, error) {
	return f.attempt, nil
}
func (f *pairingStore) ApproveNodeJoinAttemptForKey(_, fp, _ string) (bool, error) {
	f.armedFor = fp
	return true, nil
}
func (f *pairingStore) InsertAuditIdentity(*models.AuditEventIdentity) error { return nil }

func pairingPost(target, userID, body string) *http.Request {
	r := httptest.NewRequest("POST", target, strings.NewReader(body))
	r = mux.SetURLVars(r, map[string]string{"id": "7"})
	//nolint:staticcheck // the handlers read a plain string key; matching them is the point
	return r.WithContext(context.WithValue(r.Context(), "userID", userID))
}

// The owner resets their own machine. A stranger cannot: before this, nobody
// but the fleet operator could, and they were refused on a customer's machine.
func TestResetMyNodePairingIsTheOwnersOnly(t *testing.T) {
	fs := &pairingStore{selfNodeStore: selfNodeStore{node: ownedBy("me")}}
	h := &NodeHandler{d: testDeps(Deps{Store: fs})}

	w := httptest.NewRecorder()
	h.ResetMyNodePairing(w, pairingPost("/api/me/nodes/7/reset-pairing", "stranger", ""))
	if w.Code != 404 || fs.resetLogin != 0 {
		t.Fatalf("a stranger got %d and reset=%d, want 404 and nothing reset", w.Code, fs.resetLogin)
	}

	w = httptest.NewRecorder()
	h.ResetMyNodePairing(w, pairingPost("/api/me/nodes/7/reset-pairing", "me", ""))
	if w.Code != 200 || fs.resetLogin != 7 {
		t.Fatalf("the owner got %d and reset=%d, want 200 and node 7 reset", w.Code, fs.resetLogin)
	}
}

// Admit takes the fingerprint the owner read off their own machine's log, as a
// person copies it. It does not depend on what is knocking right now: anyone who
// knows the machine's id could keep that row showing their own key, and the
// owner could then never admit their machine.
func TestAdmitMyNodeTakesTheFingerprintFromTheOwner(t *testing.T) {
	full := strings.Repeat("ab", 32)
	cases := []struct {
		name      string
		body      string
		wantCode  int
		wantArmed string
	}{
		{"nothing named", `{}`, 400, ""},
		{"too short to be a key", `{"fingerprint":"abcd-ef01"}`, 400, ""},
		{"not hex", `{"fingerprint":"zzzz-zzzz-zzzz-zzzz"}`, 400, ""},
		{"the logged prefix, dashes and case as printed", `{"fingerprint":" ABCD-EF01-2345-6789 "}`, 200, "abcdef0123456789"},
		{"the full fingerprint", `{"fingerprint":"` + full + `"}`, 200, full},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs := &pairingStore{selfNodeStore: selfNodeStore{node: ownedBy("me")}, attempt: &models.NodeJoinAttempt{}}
			h := &NodeHandler{d: testDeps(Deps{Store: fs})}
			w := httptest.NewRecorder()
			h.AdmitMyNode(w, pairingPost("/api/me/nodes/7/admit", "me", c.body))
			if w.Code != c.wantCode || fs.armedFor != c.wantArmed {
				t.Fatalf("code=%d armed=%q, want %d %q (%s)", w.Code, fs.armedFor, c.wantCode, c.wantArmed, w.Body.String())
			}
			if c.wantCode != 200 && fs.rejected != 0 {
				t.Error("the machine's login was revoked for an admission that never armed")
			}
		})
	}

	t.Run("a stranger", func(t *testing.T) {
		fs := &pairingStore{selfNodeStore: selfNodeStore{node: ownedBy("me")}}
		h := &NodeHandler{d: testDeps(Deps{Store: fs})}
		w := httptest.NewRecorder()
		h.AdmitMyNode(w, pairingPost("/api/me/nodes/7/admit", "stranger", `{"fingerprint":"abcd-ef01-2345-6789"}`))
		if w.Code != 404 || fs.armedFor != "" {
			t.Fatalf("a stranger got %d and armed %q", w.Code, fs.armedFor)
		}
	})
}

// Admitting revokes the machine's current login first. A second submit of the
// key that had connected meanwhile revoked that very key, and the machine was
// locked out on a new one nobody had admitted.
func TestAdmitMyNodeLeavesAWorkingLoginAlone(t *testing.T) {
	live, old := strings.Repeat("11", 32), strings.Repeat("22", 32)
	fpOf := func(key string) string {
		raw, err := hex.DecodeString(key)
		if err != nil {
			t.Fatal(err)
		}
		return nodeauth.KeyFingerprint(raw)
	}
	knocking := &models.NodeJoinAttempt{}
	for _, c := range []struct {
		name, fp  string
		attempt   *models.NodeJoinAttempt
		wantCode  int
		wantArmed bool
	}{
		{"the live key", fpOf(live), nil, 200, false},
		{"the live key, as logged, with somebody knocking", fpOf(live)[:16], knocking, 200, false},
		{"the key that was replaced", fpOf(old)[:16], knocking, 409, false},
		{"nothing was refused", strings.Repeat("ab", 8), nil, 409, false},
		{"a new key that was refused", strings.Repeat("ab", 8), knocking, 200, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			fs := &pairingStore{selfNodeStore: selfNodeStore{node: ownedBy("me")}, liveKey: live, oldKey: old, attempt: c.attempt}
			h := &NodeHandler{d: testDeps(Deps{Store: fs})}
			w := httptest.NewRecorder()
			h.AdmitMyNode(w, pairingPost("/api/me/nodes/7/admit", "me", `{"fingerprint":"`+c.fp+`"}`))
			if w.Code != c.wantCode || (fs.armedFor != "") != c.wantArmed || (fs.rejected != 0) != c.wantArmed {
				t.Fatalf("code=%d armed=%q login revoked=%v, want %d, armed and revoked %v (%s)",
					w.Code, fs.armedFor, fs.rejected != 0, c.wantCode, c.wantArmed, w.Body.String())
			}
		})
	}
}
