package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"dylaris-core/models"
	"dylaris-core/pkg/crypto"
	"dylaris-core/services/redisacl"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// aclHook answers the ACL commands miniredis does not implement: USERS from a
// fixed list, DELUSER recorded, everything else OK.
type aclHook struct {
	users   []string
	deleted []string
}

func (h *aclHook) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h *aclHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h *aclHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		args := cmd.Args()
		if len(args) < 2 || !strings.EqualFold(fmt.Sprint(args[0]), "acl") {
			return next(ctx, cmd)
		}
		c, ok := cmd.(*redis.Cmd)
		if !ok {
			return next(ctx, cmd)
		}
		switch strings.ToUpper(fmt.Sprint(args[1])) {
		case "USERS":
			vals := make([]interface{}, len(h.users))
			for i, u := range h.users {
				vals[i] = u
			}
			c.SetVal(vals)
		case "DELUSER":
			h.deleted = append(h.deleted, fmt.Sprint(args[2]))
			c.SetVal(int64(1))
		default:
			c.SetVal("OK")
		}
		return nil
	}
}

// pruneStore answers ListNodes with `first` once, then with `later`: a node
// that enrolled on another replica while the sweep was running.
type pruneStore struct {
	first, later []models.Node
	calls        int
	// unpaired nodes hold no secret; secretErr fails every secret read.
	unpaired  map[int]bool
	secretErr error
}

func (s *pruneStore) ListNodes() ([]models.Node, error) {
	s.calls++
	if s.calls == 1 {
		return s.first, nil
	}
	return s.later, nil
}
func (s *pruneStore) GetNodeSecretEnc(id int) (string, error) {
	if s.secretErr != nil || s.unpaired[id] {
		return "", s.secretErr
	}
	return crypto.Encrypt(crypto.DeriveKey("cs", "node-redis-secret"), make([]byte, 32))
}
func (s *pruneStore) SetNodeSecretEnc(int, string) error { return nil }
func (s *pruneStore) SetNodeSecretEncIfUnchanged(int, string, string) (bool, error) {
	return false, nil
}
func (s *pruneStore) ListServersByNode(int) ([]models.Server, error) { return nil, nil }

// The prune compared a fresh ACL USERS against the node list read at the start
// of the sweep, so a node that enrolled in between had its brand-new users
// deleted right after pairing. Only a user that existed before the node list
// was read may be judged an orphan.
func TestACLPruneSparesANodeThatEnrolledDuringTheSweep(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	hook := &aclHook{users: []string{
		"default",
		"node-a", "node-a-link",
		"node-b", "node-b-link", // enrolled after the sweep's first ListNodes
		"node-gone", "node-gone-link", // a real orphan
	}}
	rdb.AddHook(hook)

	a := models.Node{ID: 1, Token: "a"}
	b := models.Node{ID: 2, Token: "b"}
	st := &pruneStore{first: []models.Node{a}, later: []models.Node{a, b}}
	r := &ACLReconciler{store: st, prov: redisacl.NewProvisioner(rdb), redis: rdb, clusterSecret: "cs"}

	r.reconcileOnce(context.Background())

	got := strings.Join(hook.deleted, ",")
	if got != "node-gone,node-gone-link" {
		t.Errorf("deleted %q, want only the orphan node-gone users", got)
	}
}

// Reset pairing clears the secret and cuts the node's Redis users. A DELUSER that
// failed, or a login that re-created the users right after it, left the revoked
// credential live for good: the row still exists, so its users counted as
// expected. A row without a secret has no users to expect. A secret that cannot
// be read says nothing about the node, so nothing is deleted then.
func TestACLPruneRemovesTheUsersOfARevokedNode(t *testing.T) {
	for _, tc := range []struct {
		name      string
		secretErr error
		want      string
	}{
		{"revoked", nil, "node-b,node-b-link,node-b-shipper-u1"},
		{"secret unreadable", errors.New("db down"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mr := miniredis.RunT(t)
			rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
			hook := &aclHook{users: []string{"default", "node-a", "node-a-link", "node-b", "node-b-link", "node-b-shipper-u1"}}
			rdb.AddHook(hook)
			nodes := []models.Node{{ID: 1, Token: "a"}, {ID: 2, Token: "b"}}
			st := &pruneStore{first: nodes, later: nodes, unpaired: map[int]bool{2: true}, secretErr: tc.secretErr}
			r := &ACLReconciler{store: st, prov: redisacl.NewProvisioner(rdb), redis: rdb, clusterSecret: "cs"}

			r.reconcileOnce(context.Background())

			if got := strings.Join(hook.deleted, ","); got != tc.want {
				t.Errorf("deleted %q, want %q", got, tc.want)
			}
		})
	}
}

// The revocation must not depend on the operator's browser staying open.
func TestRemoveNodeACLOutlivesItsRequest(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	hook := &aclHook{}
	var sawCancelled bool
	rdb.AddHook(ctxHook(func(ctx context.Context) { sawCancelled = sawCancelled || ctx.Err() != nil }))
	rdb.AddHook(hook) // answers itself, so it goes last

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	redisacl.NewProvisioner(rdb).RemoveNodeACL(ctx, "a")

	if sawCancelled || len(hook.deleted) == 0 {
		t.Errorf("deleted %v, cancelled context reached Redis: %v", hook.deleted, sawCancelled)
	}
}

// ctxHook shows each command's context to a test.
type ctxHook func(context.Context)

func (h ctxHook) DialHook(next redis.DialHook) redis.DialHook { return next }
func (h ctxHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}
func (h ctxHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		h(ctx)
		return next(ctx, cmd)
	}
}
