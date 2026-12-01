package tabs

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dylaris-core/authz"
	nodegrpc "dylaris-core/grpc"
	"dylaris-core/handlers/auth"
	"dylaris-core/models"
	"dylaris-core/services"
	"dylaris-core/store"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gorilla/websocket"
	"google.golang.org/grpc"

	pb "dylaris-proto/node"
)

// recheckStore answers the tab loader from db and the viewer lookups from its
// fields.
type recheckStore struct {
	store.Store
	db      *sql.DB
	user    *models.User
	member  bool
	enabled string
	revoked bool
}

func (f *recheckStore) RawDB() *sql.DB { return f.db }
func (f *recheckStore) GetSetting(key string) (string, error) {
	switch key {
	case "feature_tab_proxy_enabled":
		return f.enabled, nil
	case "tab_proxy_allow_public_links":
		return "true", nil
	}
	return "", nil
}
func (f *recheckStore) RevokeSession(string, time.Time) error { return nil }
func (f *recheckStore) IsSessionRevoked(string) (bool, error) { return f.revoked, nil }
func (f *recheckStore) GetUserByUsername(string) (*models.User, error) {
	if f.user == nil {
		return nil, sql.ErrNoRows
	}
	u := *f.user
	return &u, nil
}
func (f *recheckStore) GetServerByID(id int) (*models.Server, error) {
	owner := "somebody-else"
	if f.member {
		owner = "u1"
	}
	return &models.Server{ID: id, UUID: "srv-1-uuid", OwnerID: owner}, nil
}
func (f *recheckStore) GetUserPanelAuthz(string) (*int, store.CapOverrides, error) {
	return nil, store.CapOverrides{}, nil
}

func (f *recheckStore) GetServerAndAccountGrants(int, string, string) (*store.ServerGrant, *store.ServerGrant, error) {
	return nil, nil, nil
}

const recheckLabel = "abcdefghij0123456789"

func tabRow(visibility, token string, enabled bool) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "server_id", "uuid", "node_id", "mode", "port", "path", "surface",
		"visibility", "expires", "enabled", "token", "sub", "active"}).
		AddRow(2, 1, "srv-1-uuid", 7, "proxied", 8123, "/", "page", visibility, nil, enabled, token, "", "")
}

func recheckHandler(t *testing.T) (*ProxyHandler, *auth.AuthHandler, *recheckStore, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	fs := &recheckStore{db: db, enabled: "true", member: true, user: &models.User{ID: "u1", Username: "alice", Password: "hash"}}
	flags := services.NewFeatureFlags(fs)
	ah := auth.NewAuthHandler(auth.Deps{Store: fs, FeatureFlags: flags}, "test-tab-proxy-secret")
	h := NewProxyHandler(Deps{Store: fs, FeatureFlags: flags, Authz: authz.NewResolver(fs),
		TabProxyHostSuffix: "share.example.com"}, testTickets(ah))
	return h, ah, fs, mock
}

// An open stream is held to the gate it entered through, long after the ticket
// that opened it has expired.
func TestStillAllowed(t *testing.T) {
	cases := []struct {
		name       string
		visibility string // of the tab, at open and now
		ticket     bool
		token      string // now; it opened with "tok"
		disabled   bool
		change     func(*recheckStore)
		want       bool
	}{
		{"member, nothing changed", "private", true, "tok", false, nil, true},
		{"member removed", "private", true, "tok", false, func(s *recheckStore) { s.member = false }, false},
		{"signed out", "private", true, "tok", false, func(s *recheckStore) { s.revoked = true }, false},
		{"password changed", "private", true, "tok", false, func(s *recheckStore) { s.user.Password = "other" }, false},
		{"account deleted", "private", true, "tok", false, func(s *recheckStore) { s.user = nil }, false},
		{"tab disabled", "private", true, "tok", true, nil, false},
		{"public link, nothing changed", "public", false, "tok", false, nil, true},
		{"public link rotated", "public", false, "new", false, nil, false},
		{"member on a rotated public link", "public", true, "new", false, nil, true},
		{"no longer public", "private", false, "tok", false, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, ah, fs, mock := recheckHandler(t)
			r := hostReq("GET", nil)
			if c.ticket {
				raw, err := ah.IssueTabProxyTicket("sid-1", "alice", false, 1, 2, false)
				if err != nil {
					t.Fatal(err)
				}
				r.AddCookie(&http.Cookie{Name: proxyCookieName, Value: raw})
			}
			_, grant := h.resolvePublicTicket(r, proxiedTab(c.visibility, "tok"))
			if c.change != nil {
				c.change(fs)
			}
			mock.ExpectQuery("server_tabs").WillReturnRows(tabRow(c.visibility, c.token, !c.disabled))
			got := h.stillAllowed(context.Background(), recheckLabel, proxiedTab(c.visibility, "tok"), grant)
			if got != c.want {
				t.Errorf("stillAllowed = %v, want %v", got, c.want)
			}
		})
	}
	t.Run("feature switched off", func(t *testing.T) {
		h, _, fs, mock := recheckHandler(t)
		fs.enabled = "false"
		mock.ExpectQuery("server_tabs").WillReturnRows(tabRow("public", "tok", true))
		if h.stillAllowed(context.Background(), recheckLabel, proxiedTab("public", "tok"), nil) {
			t.Error("the stream outlived the feature")
		}
	})
}

// quietNode takes everything and answers nothing: an open, idle stream.
type quietNode struct{ grpc.ServerStream }

func (quietNode) Context() context.Context       { return context.Background() }
func (quietNode) Recv() (*pb.NodeMessage, error) { select {} }
func (quietNode) Send(*pb.NodeMessage) error     { return nil }

// The access check ran once, at the upgrade, so a removed viewer kept the
// socket into the container until they chose to close it.
func TestAnOpenWebSocketEndsWhenTheTabIsDisabled(t *testing.T) {
	prev := tabAccessRecheck
	tabAccessRecheck = 50 * time.Millisecond
	defer func() { tabAccessRecheck = prev }()

	h, _, _, mock := recheckHandler(t)
	reg := nodegrpc.NewRegistry()
	reg.Register(7, "tok", quietNode{})
	h.d.GRPCRegistry = reg
	mock.ExpectQuery("server_tabs").WillReturnRows(tabRow("public", "tok", true))
	mock.ExpectQuery("server_tabs").WillReturnRows(tabRow("public", "tok", true))
	mock.ExpectQuery("server_tabs").WillReturnRows(tabRow("public", "tok", false))

	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = recheckLabel + ".share.example.com"
		h.HostContent(w, r)
		close(done)
	}))
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	if _, _, err := conn.ReadMessage(); err == nil || time.Since(start) > 4*time.Second {
		t.Fatalf("the socket survived the tab being disabled (%v)", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the bridge kept running")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Errorf("the socket did not live through the check it passed: %v", err)
	}
}
